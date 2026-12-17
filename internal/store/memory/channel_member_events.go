package memory

import (
	"context"

	"telesrv/internal/domain"
)

func (s *ChannelStore) appendChannelMemberJoinLocked(channelID, userID int64, date int, source domain.ChannelMemberSource, inviterUserID int64, inviteHash string) {
	if channelID == 0 || userID == 0 {
		return
	}
	source = domain.NormalizeChannelMemberSource(source)
	if inviterUserID == userID {
		inviterUserID = 0
	}
	s.memberEvents[channelID] = append(s.memberEvents[channelID], domain.ChannelMemberEvent{
		ChannelID:     channelID,
		UserID:        userID,
		Date:          date,
		Type:          domain.ChannelMemberEventJoin,
		Source:        source,
		InviterUserID: inviterUserID,
		InviteHash:    inviteHash,
	})
}

func (s *ChannelStore) appendChannelMemberExitLocked(channelID, userID int64, date int, eventType domain.ChannelMemberEventType) {
	if channelID == 0 || userID == 0 || !eventType.IsExit() {
		return
	}
	s.memberEvents[channelID] = append(s.memberEvents[channelID], domain.ChannelMemberEvent{
		ChannelID: channelID,
		UserID:    userID,
		Date:      date,
		Type:      eventType,
		Source:    domain.ChannelMemberSourceUnknown,
	})
}

// CompactExpiredChannelMemberEvents retains the newest pre-cutoff event per
// (channel, user) and removes older rows, bounding the ledger while keeping
// the membership baseline query exact.
func (s *ChannelStore) CompactExpiredChannelMemberEvents(_ context.Context, before, limit int) (int, error) {
	if limit <= 0 {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	deleted := 0
	for channelID, events := range s.memberEvents {
		if deleted >= limit {
			break
		}
		if channel, ok := s.channels[channelID]; ok && channel.Deleted {
			drop := len(events)
			if remaining := limit - deleted; drop > remaining {
				drop = remaining
			}
			if drop >= len(events) {
				delete(s.memberEvents, channelID)
			} else {
				s.memberEvents[channelID] = events[drop:]
			}
			deleted += drop
			continue
		}
		latest := make(map[int64]int)
		for i, event := range events {
			if event.Date >= before {
				continue
			}
			j, ok := latest[event.UserID]
			if !ok || event.Date > events[j].Date || (event.Date == events[j].Date && i > j) {
				latest[event.UserID] = i
			}
		}
		if len(latest) == 0 {
			continue
		}
		keep := make(map[int]struct{}, len(latest))
		for _, index := range latest {
			keep[index] = struct{}{}
		}
		out := events[:0]
		for i, event := range events {
			if event.Date < before {
				if _, preserved := keep[i]; !preserved && deleted < limit {
					deleted++
					continue
				}
			}
			out = append(out, event)
		}
		s.memberEvents[channelID] = out
	}
	return deleted, nil
}
