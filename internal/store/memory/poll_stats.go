package memory

import (
	"context"
	"sort"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

var _ store.PollVoteEventRetentionStore = (*PollStore)(nil)

// GetPollStats aggregates durable vote events by UTC event day. Every
// accepted non-empty vote submission (including re-votes) counts on its own
// day; retractions are recorded but not counted as votes.
func (s *PollStore) GetPollStats(_ context.Context, req domain.PollStatsRequest) (domain.PollStats, error) {
	if req.PollID == 0 || !req.Period.Valid() {
		return domain.PollStats{}, domain.ErrPollInvalid
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.polls[req.PollID]; !ok {
		return domain.PollStats{}, domain.ErrPollNotFound
	}
	days, dayIndex := newMemoryStatsDays(req.Period)
	for _, event := range s.voteEvents[req.PollID] {
		if event.Type != domain.PollVoteEventVote {
			continue
		}
		if event.Date < req.Period.MinDate || event.Date >= req.Period.MaxDate {
			continue
		}
		if i, ok := dayIndex[memoryStatsDay(event.Date)]; ok {
			days[i].Votes++
		}
	}
	return domain.PollStats{PollID: req.PollID, Period: req.Period, Days: days}, nil
}

func (s *PollStore) DeleteExpiredPollVoteEvents(_ context.Context, before int, limit int) (int, error) {
	if s == nil || limit <= 0 {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pollIDs := make([]int64, 0, len(s.voteEvents))
	for pollID := range s.voteEvents {
		pollIDs = append(pollIDs, pollID)
	}
	sort.Slice(pollIDs, func(i, j int) bool { return pollIDs[i] < pollIDs[j] })
	deleted := 0
	for _, pollID := range pollIDs {
		events := s.voteEvents[pollID]
		kept := events[:0]
		for _, event := range events {
			if deleted < limit && event.Date < before {
				deleted++
				continue
			}
			kept = append(kept, event)
		}
		if len(kept) == 0 {
			delete(s.voteEvents, pollID)
		} else {
			s.voteEvents[pollID] = kept
		}
		if deleted >= limit {
			break
		}
	}
	return deleted, nil
}
