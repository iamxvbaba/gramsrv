package memory

import (
	"context"

	"telesrv/internal/domain"
)

// GetPollStats aggregates current poll_votes rows by their vote_date. Memory
// Vote writes one row per (poll,user) and overwrites it on a re-vote, so the
// daily series attributes each user's latest vote date and omits retractions.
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
	for _, vote := range s.votes[req.PollID] {
		if vote.Date < req.Period.MinDate || vote.Date >= req.Period.MaxDate {
			continue
		}
		if i, ok := dayIndex[memoryStatsDay(vote.Date)]; ok {
			days[i].Votes++
		}
	}
	return domain.PollStats{PollID: req.PollID, Period: req.Period, Days: days}, nil
}
