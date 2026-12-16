package domain

import "strings"

// ChannelMemberEventType identifies one historical channel membership event.
type ChannelMemberEventType string

const (
	// ChannelMemberEventJoin records an active membership start, including a
	// rejoin after leaving or being removed.
	ChannelMemberEventJoin ChannelMemberEventType = "join"
)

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

// ChannelMemberEvent is one durable join/leave history row. Only join events
// are written today; the schema leaves room for later membership-ledger work.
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
