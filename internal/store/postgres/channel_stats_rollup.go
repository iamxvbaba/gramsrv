package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

var (
	_ store.ChannelStatsRollupStore          = (*ChannelStore)(nil)
	_ store.ChannelStatsRollupRetentionStore = (*ChannelStore)(nil)
)

// RefreshChannelStatsRollups materializes complete UTC-day snapshots for one
// channel under a database lease. It computes each day directly (without
// overlaying existing rollups) and upserts idempotently by (channel_id, day).
func (s *ChannelStore) RefreshChannelStatsRollups(ctx context.Context, req domain.ChannelStatsRollupRefreshRequest) (domain.ChannelStatsRollupRefreshResult, error) {
	if req.ChannelID == 0 || !req.Period.Valid() || req.Period.MinDate%86400 != 0 || req.Period.MaxDate%86400 != 0 ||
		req.Owner == "" || req.LeaseTTL <= 0 {
		return domain.ChannelStatsRollupRefreshResult{}, domain.ErrChannelInvalid
	}
	now := req.Now
	if now <= 0 {
		now = nowUnix()
	}
	// Validate the channel before acquiring a lease so invalid/deleted channel
	// ids never accumulate orphaned lease rows.
	channel, err := s.GetChannelByID(ctx, req.ChannelID)
	if err != nil {
		return domain.ChannelStatsRollupRefreshResult{}, err
	}
	if channel.Deleted {
		return domain.ChannelStatsRollupRefreshResult{}, domain.ErrChannelInvalid
	}
	key := fmt.Sprintf("stats_rollup:%d:%d:%d", req.ChannelID, req.Period.MinDate, req.Period.MaxDate)
	acquired, err := s.acquirePGStatsRollupLease(ctx, key, req.Owner, now, req.LeaseTTL)
	if err != nil {
		return domain.ChannelStatsRollupRefreshResult{}, err
	}
	if !acquired {
		return domain.ChannelStatsRollupRefreshResult{Acquired: false}, nil
	}
	completed := false
	defer func() {
		if completed {
			return
		}
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, _ = s.db.Exec(releaseCtx, `
DELETE FROM channel_stats_rollup_leases
WHERE lease_key = $1 AND owner = $2`, key, req.Owner)
	}()
	// Keep the lease until its TTL expires on success instead of deleting it:
	// otherwise every worker tick would recompute the same day across instances.
	// Multi-day backfills also renew the lease between day writes using elapsed
	// time relative to the request clock, so a slow backfill never overlaps.
	started := time.Now()
	written := 0
	for dayStart := req.Period.MinDate; dayStart < req.Period.MaxDate; dayStart += 86400 {
		dayPeriod := domain.StatsPeriod{MinDate: dayStart, MaxDate: dayStart + 86400}
		actorListsTruncated := false
		stats, err := s.buildChannelStats(ctx, channel, dayPeriod, channelStatsBuildOptions{
			FullActorLists:      true,
			ActorListsTruncated: &actorListsTruncated,
		})
		if err != nil {
			return domain.ChannelStatsRollupRefreshResult{}, err
		}
		if len(stats.Days) == 0 {
			continue
		}
		var enabled *domain.StatsPercentValue
		if stats.MuteHistoryComplete {
			value := stats.EnabledNotifications
			enabled = &value
		}
		rollup := domain.ChannelStatsRollupDay{
			Day:                  domain.CloneChannelStatsDay(stats.Days[0]),
			Hours:                append([]int(nil), stats.TopHours...),
			MuteHistoryComplete:  stats.MuteHistoryComplete,
			EnabledNotifications: enabled,
			ActorListsComplete:   !actorListsTruncated,
			AdminActors:          append([]domain.ChannelStatsTopAdmin(nil), stats.TopAdmins...),
			InviterActors:        append([]domain.ChannelStatsTopInviter(nil), stats.TopInviters...),
		}
		raw, err := json.Marshal(rollup)
		if err != nil {
			return domain.ChannelStatsRollupRefreshResult{}, fmt.Errorf("marshal channel stats rollup: %w", err)
		}
		// Revalidate and extend the lease before writing so a worker whose lease
		// was stolen cannot overwrite a newer rollup with stale data.
		leaseNow := int64(now) + int64(time.Since(started).Seconds())
		tag, err := s.db.Exec(ctx, `
UPDATE channel_stats_rollup_leases
SET expires_at = GREATEST(expires_at, $3)
WHERE lease_key = $1 AND owner = $2`, key, req.Owner, leaseNow+int64(req.LeaseTTL))
		if err != nil {
			return domain.ChannelStatsRollupRefreshResult{}, fmt.Errorf("renew channel stats rollup lease: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return domain.ChannelStatsRollupRefreshResult{}, fmt.Errorf("channel stats rollup lease lost")
		}
		if _, err := s.db.Exec(ctx, `
INSERT INTO channel_stats_daily (channel_id, day, rollup, updated_at)
VALUES ($1, $2, $3::jsonb, now())
ON CONFLICT (channel_id, day)
DO UPDATE SET rollup = EXCLUDED.rollup, updated_at = now()`,
			req.ChannelID, rollup.Day.Date, string(raw)); err != nil {
			return domain.ChannelStatsRollupRefreshResult{}, fmt.Errorf("upsert channel stats rollup: %w", err)
		}
		written++
	}
	completed = true
	return domain.ChannelStatsRollupRefreshResult{Acquired: true, DaysWritten: written}, nil
}

func (s *ChannelStore) GetChannelStatsRollups(ctx context.Context, channelID int64, period domain.StatsPeriod) ([]domain.ChannelStatsRollupDay, error) {
	if channelID == 0 || !period.Valid() {
		return nil, domain.ErrChannelInvalid
	}
	dayStart := period.MinDate - period.MinDate%86400
	rows, err := s.db.Query(ctx, `
SELECT rollup::text
FROM channel_stats_daily
WHERE channel_id = $1 AND day >= $2 AND day < $3
ORDER BY day`, channelID, dayStart, period.MaxDate)
	if err != nil {
		return nil, fmt.Errorf("query channel stats rollups: %w", err)
	}
	defer rows.Close()
	out := make([]domain.ChannelStatsRollupDay, 0)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, fmt.Errorf("scan channel stats rollup: %w", err)
		}
		var rollup domain.ChannelStatsRollupDay
		if err := json.Unmarshal([]byte(raw), &rollup); err != nil {
			return nil, fmt.Errorf("decode channel stats rollup: %w", err)
		}
		out = append(out, rollup)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate channel stats rollups: %w", err)
	}
	return out, nil
}

func (s *ChannelStore) ListChannelStatsRollupChannelIDs(ctx context.Context, afterID int64, limit int) ([]int64, error) {
	if limit <= 0 {
		return nil, domain.ErrChannelInvalid
	}
	rows, err := s.db.Query(ctx, `
SELECT id
FROM channels
WHERE NOT deleted AND id > $1
ORDER BY id
LIMIT $2`, afterID, limit)
	if err != nil {
		return nil, fmt.Errorf("list channel stats rollup channels: %w", err)
	}
	defer rows.Close()
	out := make([]int64, 0, limit)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan channel stats rollup channel: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate channel stats rollup channels: %w", err)
	}
	return out, nil
}

func (s *ChannelStore) DeleteExpiredChannelStatsRollups(ctx context.Context, beforeDay int, limit int) (int, error) {
	if s == nil || s.db == nil || limit <= 0 {
		return 0, nil
	}
	tag, err := s.db.Exec(ctx, `
WITH expired AS (
    SELECT channel_id, day
    FROM channel_stats_daily
    WHERE day < $1
    ORDER BY day, channel_id
    LIMIT $2
)
DELETE FROM channel_stats_daily r
USING expired e
WHERE r.channel_id = e.channel_id AND r.day = e.day`, beforeDay, limit)
	if err != nil {
		return 0, fmt.Errorf("delete expired channel stats rollups: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

func (s *ChannelStore) DeleteExpiredChannelStatsRollupLeases(ctx context.Context, now int, limit int) (int, error) {
	if s == nil || s.db == nil || limit <= 0 {
		return 0, nil
	}
	tag, err := s.db.Exec(ctx, `
WITH expired AS (
    SELECT lease_key
    FROM channel_stats_rollup_leases
    WHERE expires_at <= $1
    ORDER BY expires_at, lease_key
    LIMIT $2
)
DELETE FROM channel_stats_rollup_leases l
USING expired e
WHERE l.lease_key = e.lease_key`, int64(now), limit)
	if err != nil {
		return 0, fmt.Errorf("delete expired channel stats rollup leases: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

func (s *ChannelStore) acquirePGStatsRollupLease(ctx context.Context, key, owner string, now, ttl int) (bool, error) {
	tag, err := s.db.Exec(ctx, `
INSERT INTO channel_stats_rollup_leases (lease_key, owner, expires_at)
VALUES ($1, $2, $3)
ON CONFLICT (lease_key)
DO UPDATE SET owner = EXCLUDED.owner, expires_at = EXCLUDED.expires_at
WHERE channel_stats_rollup_leases.expires_at <= $4`,
		key, owner, int64(now+ttl), int64(now))
	if err != nil {
		return false, fmt.Errorf("acquire channel stats rollup lease: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}
