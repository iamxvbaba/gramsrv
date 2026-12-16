package postgres

import (
	"context"
	"fmt"

	"telesrv/internal/domain"
)

// GetPollStats aggregates poll_votes by vote_date. applyPollVote upserts one
// row per (poll,user), updating vote_date on a re-vote and deleting on a
// retraction, so the daily series reflects each user's latest stored vote.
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
SELECT (vote_date / 86400) * 86400 AS day, count(*)::int
FROM poll_votes
WHERE poll_id = $1 AND vote_date >= $2 AND vote_date < $3
GROUP BY day
ORDER BY day`, req.PollID, req.Period.MinDate, req.Period.MaxDate)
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
