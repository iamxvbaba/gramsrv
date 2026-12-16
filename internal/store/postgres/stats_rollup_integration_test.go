package postgres

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"

	"telesrv/internal/domain"
	"telesrv/internal/observability/dbtrace"
)

func TestChannelStatsRollupsPostgresRefreshLeaseAndOverlay(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	suffix := randomSuffix(t)
	users := NewUserStore(pool)
	owner, err := users.Create(ctx, domain.User{AccessHash: 99701, Phone: "+1888" + suffix + "51", FirstName: "RollupOwner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	channels := NewChannelStore(pool)
	channelIDs := make([]int64, 0, 1)
	leasePrefix := "stats_rollup_test_" + suffix
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM channel_stats_rollup_leases WHERE owner LIKE $1`, leasePrefix+"%")
		_, _ = pool.Exec(ctx, `DELETE FROM channels WHERE id = ANY($1::bigint[])`, channelIDs)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, owner.ID)
	})
	period := domain.StatsPeriod{MinDate: 1_700_006_400, MaxDate: 1_700_006_400 + 2*86400}
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "PG rollup " + suffix, Broadcast: true, Date: period.MinDate - 100,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelID := created.Channel.ID
	channelIDs = append(channelIDs, channelID)
	if _, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner.ID, ChannelID: channelID, RandomID: 1, Message: "day0", Date: period.MinDate + 100,
	}); err != nil {
		t.Fatalf("send day0: %v", err)
	}
	if _, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner.ID, ChannelID: channelID, RandomID: 2, Message: "day1", Date: period.MinDate + 86400 + 100,
	}); err != nil {
		t.Fatalf("send day1: %v", err)
	}
	directCtx, directTrace := dbtrace.WithStats(ctx)
	directStats, err := channels.GetChannelStats(directCtx, domain.ChannelStatsRequest{
		ViewerUserID: owner.ID, ChannelID: channelID, Period: period,
	})
	if err != nil {
		t.Fatalf("direct stats: %v", err)
	}
	directQueries := directTrace.Snapshot().Queries
	if len(directStats.Days) != 2 || directStats.Days[0].Messages != 1 || directStats.Days[1].Messages != 1 {
		t.Fatalf("direct stats days = %+v", directStats.Days)
	}
	refreshReq := domain.ChannelStatsRollupRefreshRequest{
		ChannelID: channelID, Period: period, Owner: leasePrefix + "a", LeaseTTL: 60, Now: period.MaxDate + 10,
	}
	result, err := channels.RefreshChannelStatsRollups(ctx, refreshReq)
	if err != nil || !result.Acquired || result.DaysWritten != 2 {
		t.Fatalf("refresh = %+v/%v, want acquired with 2 days", result, err)
	}
	fastCtx, fastTrace := dbtrace.WithStats(ctx)
	fastStats, err := channels.GetChannelStats(fastCtx, domain.ChannelStatsRequest{
		ViewerUserID: owner.ID, ChannelID: channelID, Period: period,
	})
	if err != nil {
		t.Fatalf("rollup stats: %v", err)
	}
	fastQueries := fastTrace.Snapshot().Queries
	if fastQueries >= directQueries {
		t.Fatalf("rollup query count = %d, direct = %d, want fewer queries on rollup fast path", fastQueries, directQueries)
	}
	if len(fastStats.Days) != 2 || fastStats.Days[0].Messages != 1 || fastStats.Days[1].Messages != 1 ||
		len(fastStats.TopHours) != 24 {
		t.Fatalf("rollup stats days = %+v top_hours=%v", fastStats.Days, fastStats.TopHours)
	}
	rollups, err := channels.GetChannelStatsRollups(ctx, channelID, period)
	if err != nil || len(rollups) != 2 || rollups[0].Day.Messages != 1 || rollups[1].Day.Messages != 1 {
		t.Fatalf("rollups = %+v/%v", rollups, err)
	}

	key := "stats_rollup:" + strconv.FormatInt(channelID, 10) + ":" + strconv.Itoa(period.MinDate) + ":" + strconv.Itoa(period.MaxDate)
	if _, err := pool.Exec(ctx, `
INSERT INTO channel_stats_rollup_leases (lease_key, owner, expires_at)
VALUES ($1, $2, 100)
ON CONFLICT (lease_key) DO UPDATE SET owner = EXCLUDED.owner, expires_at = EXCLUDED.expires_at`,
		key, leasePrefix+"other"); err != nil {
		t.Fatalf("seed lease: %v", err)
	}
	blockedReq := refreshReq
	blockedReq.Now = 50
	if got, err := channels.RefreshChannelStatsRollups(ctx, blockedReq); err != nil || got.Acquired {
		t.Fatalf("blocked refresh = %+v/%v, want lease skipped", got, err)
	}
	expiredReq := refreshReq
	expiredReq.Now = 101
	if got, err := channels.RefreshChannelStatsRollups(ctx, expiredReq); err != nil || !got.Acquired || got.DaysWritten != 2 {
		t.Fatalf("expired-lease refresh = %+v/%v, want acquired", got, err)
	}

	sentinelHours := make([]int, 24)
	sentinelHours[3] = 5
	raw, err := json.Marshal(domain.ChannelStatsRollupDay{
		Day: domain.ChannelStatsDay{
			Date: period.MinDate, Members: 42, NewMembers: 7, Messages: 9, MutedMembers: 1,
		},
		Hours: sentinelHours,
	})
	if err != nil {
		t.Fatalf("marshal sentinel: %v", err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO channel_stats_daily (channel_id, day, rollup, updated_at)
VALUES ($1, $2, $3::jsonb, now())
ON CONFLICT (channel_id, day) DO UPDATE SET rollup = EXCLUDED.rollup`,
		channelID, period.MinDate, string(raw)); err != nil {
		t.Fatalf("seed sentinel rollup: %v", err)
	}
	stats, err := channels.GetChannelStats(ctx, domain.ChannelStatsRequest{
		ViewerUserID: owner.ID, ChannelID: channelID, Period: period,
	})
	if err != nil {
		t.Fatalf("get stats: %v", err)
	}
	if len(stats.Days) != 2 || stats.Days[0].Messages != 9 || stats.Days[0].Members != 42 ||
		stats.Days[0].NewMembers != 7 || stats.Days[1].Messages != 1 {
		t.Fatalf("stats days = %+v, want sentinel day0 overlaid", stats.Days)
	}
	if len(stats.TopHours) != 24 || stats.TopHours[3] != 5 {
		t.Fatalf("top hours = %+v, want sentinel hour 3 = 5", stats.TopHours)
	}
	refreshReq.Now = 200
	if _, err := channels.RefreshChannelStatsRollups(ctx, refreshReq); err != nil {
		t.Fatalf("refresh after sentinel: %v", err)
	}
	rollups, err = channels.GetChannelStatsRollups(ctx, channelID, period)
	if err != nil || len(rollups) != 2 || rollups[0].Day.Messages != 1 || rollups[0].Day.Members != 1 {
		t.Fatalf("refresh rollups = %+v/%v, want raw day recomputed without overlay", rollups, err)
	}
}
