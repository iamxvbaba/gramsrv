package memory

import (
	"context"

	"telesrv/internal/domain"
)

type notifyEventScopeKey struct {
	scopeKind domain.NotifyScopeKind
	peerType  domain.PeerType
	peerID    int64
	topicID   int
}

// CompactExpiredNotifySettingEvents retains the newest pre-cutoff event for
// each owner/scope and removes older rows so historical mute replay stays
// correct at the retention boundary while storage stays bounded.
func (s *PasswordStore) CompactExpiredNotifySettingEvents(_ context.Context, before, limit int) (int, error) {
	if limit <= 0 {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	channelDeleted := s.channelDeleted
	deletedChannelEvent := func(event domain.NotifySettingEvent) bool {
		return channelDeleted != nil && event.Scope.Kind == domain.NotifyScopePeer &&
			event.Scope.Peer.Type == domain.PeerTypeChannel && channelDeleted(event.Scope.Peer.ID)
	}
	deleted := 0
	for ownerUserID, events := range s.notifyEvents {
		if deleted >= limit {
			break
		}
		latest := make(map[notifyEventScopeKey]int)
		for i, event := range events {
			if event.Date >= before || deletedChannelEvent(event) {
				continue
			}
			key := notifyEventScopeKey{
				scopeKind: event.Scope.Kind,
				peerType:  event.Scope.Peer.Type,
				peerID:    event.Scope.Peer.ID,
				topicID:   event.Scope.TopicID,
			}
			j, ok := latest[key]
			if !ok || event.Date > events[j].Date || (event.Date == events[j].Date && i > j) {
				latest[key] = i
			}
		}
		keep := make(map[int]struct{}, len(latest))
		for _, index := range latest {
			keep[index] = struct{}{}
		}
		out := events[:0]
		for i, event := range events {
			if deleted < limit && deletedChannelEvent(event) {
				deleted++
				continue
			}
			if event.Date < before {
				if _, preserved := keep[i]; !preserved && deleted < limit {
					deleted++
					continue
				}
			}
			out = append(out, event)
		}
		s.notifyEvents[ownerUserID] = out
	}
	return deleted, nil
}

func (s *PasswordStore) setDeletedChannelChecker(fn func(int64) bool) {
	s.mu.Lock()
	s.channelDeleted = fn
	s.mu.Unlock()
}
