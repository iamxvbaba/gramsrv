package domain

import (
	"sort"
	"strings"
)

// ChannelMemberEventType identifies one historical channel membership event.
type ChannelMemberEventType string

const (
	// ChannelMemberEventJoin records an active membership start, including a
	// rejoin after leaving or being removed.
	ChannelMemberEventJoin ChannelMemberEventType = "join"
	// ChannelMemberEventLeave records a member leaving voluntarily.
	ChannelMemberEventLeave ChannelMemberEventType = "leave"
	// ChannelMemberEventKick records an administrator removing a member.
	ChannelMemberEventKick ChannelMemberEventType = "kick"
	// ChannelMemberEventBan records a member being moved out of the active
	// membership by a ban restriction.
	ChannelMemberEventBan ChannelMemberEventType = "ban"
)

// IsExit reports whether the event ends an active membership interval.
func (t ChannelMemberEventType) IsExit() bool {
	return t == ChannelMemberEventLeave || t == ChannelMemberEventKick || t == ChannelMemberEventBan
}

// ChannelMemberExitEventType classifies an active -> inactive membership
// transition for the durable ledger. View-message restrictions are kicks;
// other inactive bans are bans; everything else is a voluntary leave.
func ChannelMemberExitEventType(status ChannelMemberStatus, bannedRights ChannelBannedRights) ChannelMemberEventType {
	switch {
	case status == ChannelMemberKicked || bannedRights.ViewMessages:
		return ChannelMemberEventKick
	case status == ChannelMemberBanned:
		return ChannelMemberEventBan
	default:
		return ChannelMemberEventLeave
	}
}

// ChannelMemberSource classifies how a user joined a channel. Unknown is the
// honest fallback for historical/backfilled rows whose origin cannot be
// reconstructed from existing server state.
type ChannelMemberSource string

const (
	ChannelMemberSourceSearch      ChannelMemberSource = "search"
	ChannelMemberSourceInviteLink  ChannelMemberSource = "invite_link"
	ChannelMemberSourceJoinRequest ChannelMemberSource = "join_request"
	ChannelMemberSourceAdminAdd    ChannelMemberSource = "admin_add"
	ChannelMemberSourceImport      ChannelMemberSource = "import"
	ChannelMemberSourceOther       ChannelMemberSource = "other"
	ChannelMemberSourceUnknown     ChannelMemberSource = "unknown"
)

// ChannelMemberSourceOrder is the deterministic stacked-bar series order for
// NewFollowersBySourceGraph / NewMembersBySourceGraph.
var ChannelMemberSourceOrder = []ChannelMemberSource{
	ChannelMemberSourceSearch,
	ChannelMemberSourceInviteLink,
	ChannelMemberSourceJoinRequest,
	ChannelMemberSourceAdminAdd,
	ChannelMemberSourceImport,
	ChannelMemberSourceOther,
	ChannelMemberSourceUnknown,
}

// NormalizeChannelMemberSource folds empty or unrecognized source values into
// the honest unknown bucket.
func NormalizeChannelMemberSource(source ChannelMemberSource) ChannelMemberSource {
	value := ChannelMemberSource(strings.ToLower(strings.TrimSpace(string(source))))
	for _, known := range ChannelMemberSourceOrder {
		if value == known {
			return known
		}
	}
	return ChannelMemberSourceUnknown
}

// ChannelMemberEvent is one durable membership history row. Join events carry
// source/inviter attribution; exit events end the preceding active interval.
type ChannelMemberEvent struct {
	ChannelID     int64
	UserID        int64
	Date          int
	Type          ChannelMemberEventType
	Source        ChannelMemberSource
	InviterUserID int64
	InviteHash    string
}

// ChannelStatsSourceCount is one join-source bucket for a daily stats point.
type ChannelStatsSourceCount struct {
	Source ChannelMemberSource
	Count  int
}

// BuildChannelStatsSources normalizes raw join-source buckets and returns
// non-zero counts in ChannelMemberSourceOrder.
func BuildChannelStatsSources(counts map[ChannelMemberSource]int) []ChannelStatsSourceCount {
	merged := make(map[ChannelMemberSource]int, len(counts))
	for source, count := range counts {
		if count <= 0 {
			continue
		}
		merged[NormalizeChannelMemberSource(source)] += count
	}
	out := make([]ChannelStatsSourceCount, 0, len(merged))
	for _, source := range ChannelMemberSourceOrder {
		if count := merged[source]; count > 0 {
			out = append(out, ChannelStatsSourceCount{Source: source, Count: count})
		}
	}
	return out
}

// ChannelMembershipReplay is the event-time membership snapshot derived from
// the durable channel_member_events ledger for one stats period.
type ChannelMembershipReplay struct {
	Previous         int
	Current          int
	ActiveUserIDs    []int64
	DayMembers       []int
	DayNew           []int
	DaySources       [][]ChannelStatsSourceCount
	DayActiveUserIDs [][]int64
}

// ActiveUserUnion returns the sorted set of users active on any day in the
// stats period.
func (r ChannelMembershipReplay) ActiveUserUnion() []int64 {
	seen := make(map[int64]struct{})
	for _, userIDs := range r.DayActiveUserIDs {
		for _, userID := range userIDs {
			if userID != 0 {
				seen[userID] = struct{}{}
			}
		}
	}
	out := make([]int64, 0, len(seen))
	for userID := range seen {
		out = append(out, userID)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// ReplayChannelMembership replays the full membership event ledger. Events for
// the same timestamp must already be in insertion order; a stable sort by date
// preserves that order while tolerating unsorted callers.
func ReplayChannelMembership(events []ChannelMemberEvent, period StatsPeriod, days []ChannelStatsDay) ChannelMembershipReplay {
	ordered := append([]ChannelMemberEvent(nil), events...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Date < ordered[j].Date })
	active := make(map[int64]struct{})
	baselineAt := period.MinDate - 1
	idx := 0
	for idx < len(ordered) && ordered[idx].Date <= baselineAt {
		applyChannelMembershipEvent(active, ordered[idx])
		idx++
	}
	return replayChannelMembershipPeriod(active, ordered[idx:], period, days)
}

// ReplayChannelMembershipFromBaseline replays period events on top of an
// already resolved active-member snapshot at period.MinDate-1. This keeps the
// PostgreSQL path from scanning unbounded pre-period event history.
func ReplayChannelMembershipFromBaseline(baselineActive []int64, events []ChannelMemberEvent, period StatsPeriod, days []ChannelStatsDay) ChannelMembershipReplay {
	active := make(map[int64]struct{}, len(baselineActive))
	for _, userID := range baselineActive {
		if userID != 0 {
			active[userID] = struct{}{}
		}
	}
	ordered := append([]ChannelMemberEvent(nil), events...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Date < ordered[j].Date })
	return replayChannelMembershipPeriod(active, ordered, period, days)
}

func replayChannelMembershipPeriod(
	active map[int64]struct{},
	events []ChannelMemberEvent,
	period StatsPeriod,
	days []ChannelStatsDay,
) ChannelMembershipReplay {
	out := ChannelMembershipReplay{
		Previous:         len(active),
		DayMembers:       make([]int, len(days)),
		DayNew:           make([]int, len(days)),
		DaySources:       make([][]ChannelStatsSourceCount, len(days)),
		DayActiveUserIDs: make([][]int64, len(days)),
	}
	eventIdx := 0
	var activeIDs []int64
	for i := range days {
		dayEnd := days[i].Date + 86400 - 1
		if dayEnd >= period.MaxDate {
			dayEnd = period.MaxDate - 1
		}
		var sources map[ChannelMemberSource]int
		changed := false
		for eventIdx < len(events) && events[eventIdx].Date <= dayEnd {
			event := events[eventIdx]
			eventIdx++
			if event.Date < period.MinDate || event.Date >= period.MaxDate {
				continue
			}
			if applyChannelMembershipEvent(active, event) {
				changed = true
			}
			if event.Type == ChannelMemberEventJoin {
				out.DayNew[i]++
				if sources == nil {
					sources = make(map[ChannelMemberSource]int)
				}
				sources[NormalizeChannelMemberSource(event.Source)]++
			}
		}
		out.DayMembers[i] = len(active)
		out.DaySources[i] = BuildChannelStatsSources(sources)
		if changed || activeIDs == nil {
			activeIDs = make([]int64, 0, len(active))
			for userID := range active {
				activeIDs = append(activeIDs, userID)
			}
			sort.Slice(activeIDs, func(a, b int) bool { return activeIDs[a] < activeIDs[b] })
		}
		// Reuse the previous sorted slice for unchanged days instead of allocating
		// and sorting an identical identity list for every day of the period.
		out.DayActiveUserIDs[i] = activeIDs
	}
	out.Current = len(active)
	out.ActiveUserIDs = append([]int64(nil), activeIDs...)
	return out
}

func applyChannelMembershipEvent(active map[int64]struct{}, event ChannelMemberEvent) bool {
	if event.UserID == 0 {
		return false
	}
	switch {
	case event.Type == ChannelMemberEventJoin:
		if _, exists := active[event.UserID]; exists {
			return false
		}
		active[event.UserID] = struct{}{}
		return true
	case event.Type.IsExit():
		if _, exists := active[event.UserID]; !exists {
			return false
		}
		delete(active, event.UserID)
		return true
	default:
		return false
	}
}
