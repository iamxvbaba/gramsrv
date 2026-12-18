package store

import (
	"context"

	"telesrv/internal/domain"
)

// PollStore persists the authoritative poll state (definition + closed + secret) and voter-list
// queries. Voting/closing goes through message-side entry points such as
// MessageStore.VoteMessagePoll / ChannelStore.VoteChannelMessagePoll (which need message
// visibility checks); this interface only handles creating the poll on send and the
// getPollVotes list.
type PollStore interface {
	CreatePoll(ctx context.Context, def domain.PollDefinition) error
	GetPollDefinition(ctx context.Context, pollID int64) (domain.PollDefinition, bool, error)
	ListPollVotes(ctx context.Context, req domain.PollVotesListRequest) (domain.PollVotesList, error)
}

// PollOpenAnswerStore is the optional capability for polls with open_answers
// (messages.addPollAnswer / messages.deletePollAnswer).
type PollOpenAnswerStore interface {
	AddPollOption(ctx context.Context, pollID int64, answer domain.MessagePollAnswer, date int) (domain.PollDefinition, error)
	// RemovePollOption removes option from the definition and strips it from
	// existing votes, recording a vote/retract event at date for each affected
	// vote while preserving any other selected options.
	RemovePollOption(ctx context.Context, pollID int64, option []byte, date int) (domain.PollDefinition, error)
}

// PollUnreadVoteStore is the optional per-account poll-vote read boundary
// capability used by messages.getUnreadPollVotes / messages.readPollVotes.
type PollUnreadVoteStore interface {
	GetPollVotesReadDate(ctx context.Context, userID int64, peer domain.Peer, topMsgID int) (int, error)
	SetPollVotesReadDate(ctx context.Context, userID int64, peer domain.Peer, topMsgID, date int) error
	PollVoteCountAfter(ctx context.Context, pollIDs []int64, after int) (map[int64]int, error)
}

// UnreadPollVotesReadiness is optionally implemented by unread-poll-vote stores
// whose direct query capability requires runtime wiring (the memory stores need
// the shared poll authority attached). Services return supported=false while
// the store reports not ready so the RPC layer uses its fallback scan instead
// of silently returning an empty page. PostgreSQL stores always have direct
// queries and need not implement this.
type UnreadPollVotesReadiness interface {
	UnreadPollVotesReady() bool
}

// PollStatsStore is the optional poll statistics capability. It aggregates
// durable vote events into UTC-day buckets: each accepted non-empty vote
// submission (including re-votes) counts on its event day, and retraction
// events are not counted as votes.
type PollStatsStore interface {
	GetPollStats(ctx context.Context, req domain.PollStatsRequest) (domain.PollStats, error)
}

// PollVoteEventRetentionStore reclaims durable poll vote-history rows older
// than the configured stats horizon. Current poll_votes snapshots and poll
// definitions are authoritative product state and are never removed here.
type PollVoteEventRetentionStore interface {
	DeleteExpiredPollVoteEvents(ctx context.Context, before int, limit int) (int, error)
}
