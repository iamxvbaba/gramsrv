package polls

import (
	"context"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// Service provides send-time creation of authoritative poll state and voter list queries.
// Voting/closing goes through the messages/channels services (message visibility is required) and not through this service.
type Service struct {
	polls store.PollStore
}

// NewService creates the poll service.
func NewService(polls store.PollStore) *Service {
	return &Service{polls: polls}
}

// CreatePoll persists the authoritative poll row before the message is sent (orphan rows from failed sends are harmless).
func (s *Service) CreatePoll(ctx context.Context, def domain.PollDefinition) error {
	if s == nil || s.polls == nil {
		return domain.ErrPollInvalid
	}
	if def.ID == 0 || def.CreatorUserID == 0 || len(def.Options) < domain.MinPollAnswers || len(def.Options) > domain.MaxPollAnswers {
		return domain.ErrPollInvalid
	}
	return s.polls.CreatePoll(ctx, def)
}

// GetPollDefinition returns the authoritative definition (used by getPollVotes for public_voters/broadcast checks).
func (s *Service) GetPollDefinition(ctx context.Context, pollID int64) (domain.PollDefinition, bool, error) {
	if s == nil || s.polls == nil || pollID == 0 {
		return domain.PollDefinition{}, false, nil
	}
	return s.polls.GetPollDefinition(ctx, pollID)
}

// ListPollVotes lists voters with pagination (only public_voters polls are allowed by the rpc layer).
func (s *Service) ListPollVotes(ctx context.Context, req domain.PollVotesListRequest) (domain.PollVotesList, error) {
	if s == nil || s.polls == nil {
		return domain.PollVotesList{}, domain.ErrPollNotFound
	}
	if req.PollID == 0 || req.Limit <= 0 || req.Limit > domain.MaxPollVotesPageLimit {
		return domain.PollVotesList{}, domain.ErrPollInvalid
	}
	return s.polls.ListPollVotes(ctx, req)
}

// AddPollOption appends an answer option (with its display metadata and author)
// to an open-answers poll at the supplied clock date.
func (s *Service) AddPollOption(ctx context.Context, pollID int64, answer domain.MessagePollAnswer, date int) (domain.PollDefinition, error) {
	if s == nil || s.polls == nil {
		return domain.PollDefinition{}, domain.ErrPollNotFound
	}
	storeSvc, ok := s.polls.(store.PollOpenAnswerStore)
	if !ok {
		return domain.PollDefinition{}, domain.ErrPollInvalid
	}
	if len(answer.Option) == 0 {
		return domain.PollDefinition{}, domain.ErrPollInvalid
	}
	return storeSvc.AddPollOption(ctx, pollID, answer, date)
}

// RemovePollOption removes an answer option from an open-answers poll and
// records vote/retract events for affected voters at date.
func (s *Service) RemovePollOption(ctx context.Context, pollID int64, option []byte, date int) (domain.PollDefinition, error) {
	if s == nil || s.polls == nil {
		return domain.PollDefinition{}, domain.ErrPollNotFound
	}
	storeSvc, ok := s.polls.(store.PollOpenAnswerStore)
	if !ok {
		return domain.PollDefinition{}, domain.ErrPollInvalid
	}
	return storeSvc.RemovePollOption(ctx, pollID, option, date)
}

// GetPollVotesReadDate returns the account's poll-vote read boundary for a peer.
func (s *Service) GetPollVotesReadDate(ctx context.Context, userID int64, peer domain.Peer, topMsgID int) (int, error) {
	if s == nil || s.polls == nil {
		return 0, nil
	}
	storeSvc, ok := s.polls.(store.PollUnreadVoteStore)
	if !ok {
		return 0, nil
	}
	return storeSvc.GetPollVotesReadDate(ctx, userID, peer, topMsgID)
}

// SetPollVotesReadDate persists the account's poll-vote read boundary.
func (s *Service) SetPollVotesReadDate(ctx context.Context, userID int64, peer domain.Peer, topMsgID, date int) error {
	if s == nil || s.polls == nil {
		return nil
	}
	storeSvc, ok := s.polls.(store.PollUnreadVoteStore)
	if !ok {
		return nil
	}
	return storeSvc.SetPollVotesReadDate(ctx, userID, peer, topMsgID, date)
}

// PollVoteCountAfter counts votes newer than the read boundary per poll.
func (s *Service) PollVoteCountAfter(ctx context.Context, pollIDs []int64, after int) (map[int64]int, error) {
	if s == nil || s.polls == nil || len(pollIDs) == 0 {
		return map[int64]int{}, nil
	}
	storeSvc, ok := s.polls.(store.PollUnreadVoteStore)
	if !ok {
		return map[int64]int{}, nil
	}
	return storeSvc.PollVoteCountAfter(ctx, pollIDs, after)
}

// GetStats returns event-time vote buckets for one poll from durable vote events.
func (s *Service) GetStats(ctx context.Context, req domain.PollStatsRequest) (domain.PollStats, error) {
	if s == nil || s.polls == nil {
		return domain.PollStats{}, domain.ErrPollNotFound
	}
	if req.PollID == 0 || !req.Period.Valid() {
		return domain.PollStats{}, domain.ErrPollInvalid
	}
	storeSvc, ok := s.polls.(store.PollStatsStore)
	if !ok {
		return domain.PollStats{}, domain.ErrPollInvalid
	}
	return storeSvc.GetPollStats(ctx, req)
}
