package postgres

import (
	"context"
	"fmt"

	"telesrv/internal/domain"
)

// GetPollStats aggregates durable poll_vote_events by UTC event day. Every
// accepted non-empty vote submission (including re-votes) counts on its own
// day; retraction events are recorded but not counted as votes.
func (s *PollStore) GetPollStats(ctx context.Context, req domain.PollStatsRequest) (domain.PollStats, error) {
	if req.PollID == 0 || !req.Period.Valid() {
		return domain.PollStats{}, domain.ErrPollInvalid
	}
	var exists bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM polls WHERE poll_id = $1)`, req.PollID).Scan(&exists); err != nil {
		return domain.PollStats{}, fmt.Errorf("check poll for stats: %w", err)
	}
	if !exists {
		return domain.PollStats{}, domain.ErrPollNotFound
	}
	days, dayIndex := newPGStatsDays(req.Period)
	rows, err := s.db.Query(ctx, `
SELECT (event_date / 86400) * 86400 AS day, count(*)::int
FROM poll_vote_events
WHERE poll_id = $1 AND event_type = $2 AND event_date >= $3 AND event_date < $4
GROUP BY day
ORDER BY day`, req.PollID, string(domain.PollVoteEventVote), req.Period.MinDate, req.Period.MaxDate)
	if err != nil {
		return domain.PollStats{}, fmt.Errorf("query poll stats votes: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var date, votes int
		if err := rows.Scan(&date, &votes); err != nil {
			return domain.PollStats{}, fmt.Errorf("scan poll stats vote day: %w", err)
		}
		if i, ok := dayIndex[date]; ok {
			days[i].Votes = votes
		}
	}
	if err := rows.Err(); err != nil {
		return domain.PollStats{}, fmt.Errorf("iterate poll stats votes: %w", err)
	}
	return domain.PollStats{PollID: req.PollID, Period: req.Period, Days: days}, nil
}
