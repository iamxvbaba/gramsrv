package domain

import "sort"

// NotifySettingEventType identifies one durable notification-setting history row.
type NotifySettingEventType string

const (
	NotifySettingEventUpdate NotifySettingEventType = "update"
	NotifySettingEventReset  NotifySettingEventType = "reset"
)

// NotifySettingEvent is one durable notification setting change used to replay
// effective mute state for channel statistics. MuteUntil carries only the
// scope's mute override (nil means inherit the category/default).
type NotifySettingEvent struct {
	OwnerUserID int64
	Type        NotifySettingEventType
	Date        int
	Scope       NotifyScope
	MuteUntil   *int
}

// ChannelNotifyScopeKind maps a channel to the category notification scope it
// inherits when no whole-peer override exists.
func ChannelNotifyScopeKind(channel Channel) NotifyScopeKind {
	if channel.Broadcast {
		return NotifyScopeBroadcasts
	}
	return NotifyScopeChats
}

// MutedMembersByDay replays notification-setting events for the users active at
// each UTC day boundary and returns the daily active-member mute count. The
// boundary matches ChannelMembershipReplay's day-end snapshot. Events may be
// unsorted across users; same-timestamp events preserve caller order.
func MutedMembersByDay(
	membership ChannelMembershipReplay,
	days []ChannelStatsDay,
	period StatsPeriod,
	channelID int64,
	category NotifyScopeKind,
	events []NotifySettingEvent,
) []int {
	out := make([]int, len(days))
	byUser := make(map[int64][]NotifySettingEvent)
	for _, event := range events {
		if event.OwnerUserID == 0 || event.Date <= 0 {
			continue
		}
		if !notifyEventRelevantToChannel(event, channelID, category) {
			continue
		}
		byUser[event.OwnerUserID] = append(byUser[event.OwnerUserID], event)
	}
	if len(byUser) == 0 || len(days) == 0 {
		return out
	}
	mutedByUser := make(map[int64][]bool, len(byUser))
	for userID, userEvents := range byUser {
		sort.SliceStable(userEvents, func(i, j int) bool { return userEvents[i].Date < userEvents[j].Date })
		states := make([]bool, len(days))
		var peerMute, categoryMute *int
		eventIdx := 0
		for dayIdx, day := range days {
			at := day.Date + 86400 - 1
			if at >= period.MaxDate {
				at = period.MaxDate - 1
			}
			for eventIdx < len(userEvents) && userEvents[eventIdx].Date <= at {
				event := userEvents[eventIdx]
				eventIdx++
				switch event.Type {
				case NotifySettingEventReset:
					peerMute = nil
					categoryMute = nil
				case NotifySettingEventUpdate:
					mute := cloneNotifyMuteUntil(event.MuteUntil)
					switch {
					case event.Scope.Kind == NotifyScopePeer && event.Scope.Peer.Type == PeerTypeChannel &&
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
			states[dayIdx] = effective != nil && *effective > at
		}
		mutedByUser[userID] = states
	}
	for dayIdx := range days {
		if dayIdx >= len(membership.DayActiveUserIDs) {
			continue
		}
		for _, userID := range membership.DayActiveUserIDs[dayIdx] {
			states, ok := mutedByUser[userID]
			if ok && states[dayIdx] {
				out[dayIdx]++
			}
		}
	}
	return out
}

func notifyEventRelevantToChannel(event NotifySettingEvent, channelID int64, category NotifyScopeKind) bool {
	if event.Type == NotifySettingEventReset {
		return true
	}
	if event.Type != NotifySettingEventUpdate {
		return false
	}
	switch event.Scope.Kind {
	case NotifyScopePeer:
		return event.Scope.Peer.Type == PeerTypeChannel && event.Scope.Peer.ID == channelID && event.Scope.TopicID == 0
	case category:
		return event.Scope.TopicID == 0 && event.Scope.Peer.Type == "" && event.Scope.Peer.ID == 0
	default:
		return false
	}
}

func cloneNotifyMuteUntil(value *int) *int {
	if value == nil {
		return nil
	}
	copied := *value
	return &copied
}
