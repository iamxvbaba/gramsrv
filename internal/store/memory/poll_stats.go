package memory

import (
	"context"

	"telesrv/internal/domain"
)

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
