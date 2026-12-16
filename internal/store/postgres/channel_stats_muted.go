package postgres

import (
	"context"
	"fmt"
	"sort"

	"telesrv/internal/domain"
)

// loadPGMutedMembersByDay replays notification-setting history only for users
// who actually have relevant settings events, using per-day active bitsets
// derived from the bounded period membership events instead of materializing
// a full active-user ID list for every day of the period.
func (s *ChannelStore) loadPGMutedMembersByDay(
	ctx context.Context,
	req domain.ChannelStatsRequest,
	channelID int64,
	category domain.NotifyScopeKind,
	days []domain.ChannelStatsDay,
	membershipEvents []domain.ChannelMemberEvent,
	notifyEvents []domain.NotifySettingEvent,
) ([]int, error) {
	out := make([]int, len(days))
	if len(days) == 0 || len(notifyEvents) == 0 {
		return out, nil
	}
	byUser := make(map[int64][]domain.NotifySettingEvent)
	for _, event := range notifyEvents {
		if event.OwnerUserID == 0 || event.Date <= 0 {
			continue
		}
		if !pgNotifyEventRelevantToChannel(event, channelID, category) {
			continue
		}
		byUser[event.OwnerUserID] = append(byUser[event.OwnerUserID], event)
	}
	if len(byUser) == 0 {
		return out, nil
	}
	membershipByUser := make(map[int64][]domain.ChannelMemberEvent, len(byUser))
	for _, event := range membershipEvents {
		if event.UserID == 0 {
			continue
		}
		if _, tracked := byUser[event.UserID]; !tracked {
			continue
		}
		membershipByUser[event.UserID] = append(membershipByUser[event.UserID], event)
	}

	// Baseline active state at period.MinDate-1 for tracked notify users. The
	// join reads the ledger directly so no active-user parameter array is sent.
	active := make(map[int64]bool)
	rows, err := s.db.Query(ctx, `
SELECT DISTINCT ON (e.user_id) e.user_id, e.event_type
FROM channel_member_events e
JOIN (
  SELECT DISTINCT n.owner_user_id
  FROM notify_setting_events n
  WHERE n.event_date < $2
    AND n.event_type IN ('update', 'reset')
    AND (
      n.event_type = 'reset'
      OR (n.scope_kind = 'peer' AND n.peer_type = 'channel' AND n.peer_id = $1 AND n.topic_id = 0)
      OR (n.scope_kind = $3 AND n.peer_type = '' AND n.peer_id = 0 AND n.topic_id = 0)
    )
) tracked ON tracked.owner_user_id = e.user_id
WHERE e.channel_id = $1 AND e.event_date < $4
ORDER BY e.user_id, e.event_date DESC, e.id DESC`,
		channelID, req.Period.MaxDate, string(category), req.Period.MinDate)
	if err != nil {
		return nil, fmt.Errorf("query channel stats notify membership baseline: %w", err)
	}
	for rows.Next() {
		var userID int64
		var eventType string
		if err := rows.Scan(&userID, &eventType); err != nil {
			rows.Close()
			return nil, err
		}
		if domain.ChannelMemberEventType(eventType) == domain.ChannelMemberEventJoin {
			active[userID] = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	for userID, userEvents := range byUser {
		sort.SliceStable(userEvents, func(i, j int) bool { return userEvents[i].Date < userEvents[j].Date })
		userMembership := membershipByUser[userID]
		sort.SliceStable(userMembership, func(i, j int) bool { return userMembership[i].Date < userMembership[j].Date })

		isActive := active[userID]
		eventIdx := 0
		var activeBits uint64
		for dayIdx, day := range days {
			at := day.Date + 86400 - 1
			if at >= req.Period.MaxDate {
				at = req.Period.MaxDate - 1
			}
			for eventIdx < len(userMembership) && userMembership[eventIdx].Date <= at {
				event := userMembership[eventIdx]
				eventIdx++
				if event.Date < req.Period.MinDate || event.Date >= req.Period.MaxDate {
					continue
				}
				switch {
				case event.Type == domain.ChannelMemberEventJoin:
					isActive = true
				case event.Type.IsExit():
					isActive = false
				}
			}
			if isActive {
				activeBits |= uint64(1) << uint(dayIdx)
			}
		}

		var peerMute, categoryMute *int
		eventIdx = 0
		for dayIdx, day := range days {
			at := day.Date + 86400 - 1
			if at >= req.Period.MaxDate {
				at = req.Period.MaxDate - 1
			}
			for eventIdx < len(userEvents) && userEvents[eventIdx].Date <= at {
				event := userEvents[eventIdx]
				eventIdx++
				switch event.Type {
				case domain.NotifySettingEventReset:
					peerMute = nil
					categoryMute = nil
				case domain.NotifySettingEventUpdate:
					mute := clonePGNotifyMuteUntil(event.MuteUntil)
					switch {
					case event.Scope.Kind == domain.NotifyScopePeer && event.Scope.Peer.Type == domain.PeerTypeChannel &&
						event.Scope.Peer.ID == channelID && event.Scope.TopicID == 0:
						peerMute = mute
					case event.Scope.Kind == category && event.Scope.Peer.Type == "" &&
						event.Scope.Peer.ID == 0 && event.Scope.TopicID == 0:
						categoryMute = mute
					}
				}
			}
			effective := peerMute
			if effective == nil {
				effective = categoryMute
			}
			if activeBits&(uint64(1)<<uint(dayIdx)) != 0 && effective != nil && *effective > at {
				out[dayIdx]++
			}
		}
	}
	return out, nil
}

func pgNotifyEventRelevantToChannel(event domain.NotifySettingEvent, channelID int64, category domain.NotifyScopeKind) bool {
	if event.Type == domain.NotifySettingEventReset {
		return true
	}
	if event.Type != domain.NotifySettingEventUpdate {
		return false
	}
	switch event.Scope.Kind {
	case domain.NotifyScopePeer:
		return event.Scope.Peer.Type == domain.PeerTypeChannel && event.Scope.Peer.ID == channelID && event.Scope.TopicID == 0
	case category:
		return event.Scope.TopicID == 0 && event.Scope.Peer.Type == "" && event.Scope.Peer.ID == 0
	default:
		return false
	}
}

func clonePGNotifyMuteUntil(value *int) *int {
	if value == nil {
		return nil
	}
	copied := *value
	return &copied
}
