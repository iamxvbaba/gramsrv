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

func TestChannelStatsRollupPostgresMarksTruncatedActorListsIncomplete(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	suffix := randomSuffix(t)
	users := NewUserStore(pool)
	owner, err := users.Create(ctx, domain.User{AccessHash: 99761, Phone: "+1888" + suffix + "61", FirstName: "RollupTruncOwner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	actorIDs := make([]int64, 0, domain.MaxChannelStatsRollupActors+1)
	for i := 0; i < domain.MaxChannelStatsRollupActors+1; i++ {
		actor, err := users.Create(ctx, domain.User{
			AccessHash: int64(997700 + i),
			Phone:      "+1999" + suffix + strconv.Itoa(100+i),
			FirstName:  "RollupActor" + strconv.Itoa(i),
		})
		if err != nil {
			t.Fatalf("create actor %d: %v", i, err)
		}
		actorIDs = append(actorIDs, actor.ID)
	}
	channels := NewChannelStore(pool)
	day := 1_700_006_400
	period := domain.StatsPeriod{MinDate: day, MaxDate: day + 86400}
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "PG rollup truncation " + suffix, Broadcast: true, Date: day - 100,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelID := created.Channel.ID
	userIDs := append([]int64{owner.ID}, actorIDs...)
	leasePrefix := "stats_rollup_trunc_test_" + suffix
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM channel_stats_rollup_leases WHERE owner LIKE $1`, leasePrefix+"%")
		_, _ = pool.Exec(ctx, `DELETE FROM channel_stats_daily WHERE channel_id = $1`, channelID)
		_, _ = pool.Exec(ctx, `DELETE FROM channels WHERE id = $1`, channelID)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = ANY($1::bigint[])`, userIDs)
	})
	for i, actorID := range actorIDs {
		if _, err := pool.Exec(ctx, `
INSERT INTO channel_admin_log_events (channel_id, id, actor_user_id, event_date, event_type)
VALUES ($1, $2, $3, $4, 'delete_message')`, channelID, i+1, actorID, day+100); err != nil {
			t.Fatalf("seed admin event %d: %v", i, err)
		}
	}
	refresh, err := channels.RefreshChannelStatsRollups(ctx, domain.ChannelStatsRollupRefreshRequest{
		ChannelID: channelID, Period: period, Owner: leasePrefix + "a", LeaseTTL: 60, Now: day + 1000,
	})
	if err != nil || !refresh.Acquired || refresh.DaysWritten != 1 {
		t.Fatalf("refresh rollup = %+v/%v, want one day", refresh, err)
	}
	rollups, err := channels.GetChannelStatsRollups(ctx, channelID, period)
	if err != nil || len(rollups) != 1 {
		t.Fatalf("rollups = %+v/%v, want one", rollups, err)
	}
	if rollups[0].ActorListsComplete {
		t.Fatal("truncated actor rollup marked ActorListsComplete")
	}
	if len(rollups[0].AdminActors) != domain.MaxChannelStatsRollupActors {
		t.Fatalf("rollup admin actors = %d, want capped %d", len(rollups[0].AdminActors), domain.MaxChannelStatsRollupActors)
	}
}

func TestStatsRetentionPostgresRollupsLeasesAndPollEvents(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	suffix := randomSuffix(t)
	base := 1_600_000_000 - 1_600_000_000%86400
	oldDay := base
	recentDay := base + 86400
	cutoff := oldDay + 1000
	users := NewUserStore(pool)
	owner, err := users.Create(ctx, domain.User{AccessHash: 99751, Phone: "+1888" + suffix + "57", FirstName: "StatsRetentionOwner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	channels := NewChannelStore(pool)
	channelIDs := make([]int64, 0, 1)
	leasePrefix := "stats_retention_test_" + suffix
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM channel_stats_rollup_leases WHERE lease_key LIKE $1`, leasePrefix+"%")
		_, _ = pool.Exec(ctx, `DELETE FROM channels WHERE id = ANY($1::bigint[])`, channelIDs)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, owner.ID)
	})
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "PG stats retention " + suffix, Broadcast: true, Date: base - 100,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelID := created.Channel.ID
	channelIDs = append(channelIDs, channelID)
	if _, err := pool.Exec(ctx, `
INSERT INTO channel_stats_daily (channel_id, day, rollup, updated_at)
VALUES ($1, $2, '{}'::jsonb, now()), ($1, $3, '{}'::jsonb, now())`, channelID, oldDay, recentDay); err != nil {
		t.Fatalf("seed rollups: %v", err)
	}
	expiredKey := leasePrefix + ":expired"
	activeKey := leasePrefix + ":active"
	if _, err := pool.Exec(ctx, `
INSERT INTO channel_stats_rollup_leases (lease_key, owner, expires_at)
VALUES ($1, $3, 100), ($2, $3, 1000)`, expiredKey, activeKey, leasePrefix); err != nil {
		t.Fatalf("seed leases: %v", err)
	}
	if _, err := channels.DeleteExpiredChannelStatsRollups(ctx, cutoff, 100); err != nil {
		t.Fatalf("delete expired rollups: %v", err)
	}
	var oldRows, recentRows int
	if err := pool.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE day = $2)::int, count(*) FILTER (WHERE day = $3)::int
FROM channel_stats_daily WHERE channel_id = $1`, channelID, oldDay, recentDay).Scan(&oldRows, &recentRows); err != nil {
		t.Fatalf("count retained rollups: %v", err)
	}
	if oldRows != 0 || recentRows != 1 {
		t.Fatalf("retained rollups old/recent = %d/%d, want 0/1", oldRows, recentRows)
	}
	leases, err := channels.DeleteExpiredChannelStatsRollupLeases(ctx, 500, 100)
	if err != nil || leases < 1 {
		t.Fatalf("delete expired leases = %d/%v, want at least 1", leases, err)
	}
	if err := pool.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE lease_key = $1)::int, count(*) FILTER (WHERE lease_key = $2)::int
FROM channel_stats_rollup_leases`, expiredKey, activeKey).Scan(&oldRows, &recentRows); err != nil {
		t.Fatalf("count retained leases: %v", err)
	}
	if oldRows != 0 || recentRows != 1 {
		t.Fatalf("retained leases expired/active = %d/%d, want 0/1", oldRows, recentRows)
	}

	pollID := int64(base + 777)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM polls WHERE poll_id = $1`, pollID)
	})
	polls := NewPollStore(pool)
	def := domain.PollDefinition{
		ID: pollID, CreatorUserID: owner.ID,
		Options: [][]byte{[]byte("a"), []byte("b")},
	}
	if err := polls.CreatePoll(ctx, def); err != nil {
		t.Fatalf("create poll: %v", err)
	}
	if err := applyPollVote(ctx, pool, def, 990001, [][]byte{[]byte("a")}, cutoff-100); err != nil {
		t.Fatalf("old poll vote: %v", err)
	}
	if err := applyPollVote(ctx, pool, def, 990002, [][]byte{[]byte("b")}, cutoff+100); err != nil {
		t.Fatalf("recent poll vote: %v", err)
	}
	if deleted, err := polls.DeleteExpiredPollVoteEvents(ctx, cutoff, 100); err != nil || deleted < 1 {
		t.Fatalf("delete expired poll vote events = %d/%v, want at least 1", deleted, err)
	}
	var voteEvents, oldVoteEvents int
	if err := pool.QueryRow(ctx, `
SELECT count(*)::int, count(*) FILTER (WHERE event_date < $2)::int
FROM poll_vote_events WHERE poll_id = $1`, pollID, cutoff).Scan(&voteEvents, &oldVoteEvents); err != nil {
		t.Fatalf("count retained poll events: %v", err)
	}
	if voteEvents != 1 || oldVoteEvents != 0 {
		t.Fatalf("retained poll events total/old = %d/%d, want 1/0", voteEvents, oldVoteEvents)
	}
	var snapshotVotes int
	if err := pool.QueryRow(ctx, `SELECT count(*)::int FROM poll_votes WHERE poll_id = $1`, pollID).Scan(&snapshotVotes); err != nil {
		t.Fatalf("count poll vote snapshots: %v", err)
	}
	if snapshotVotes != 2 {
		t.Fatalf("poll_votes snapshots = %d, want 2 (retention must not delete current poll state)", snapshotVotes)
	}
}

func TestChannelStatsRollupsPostgresPeriodAggregatesFastPath(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	suffix := randomSuffix(t)
	var historyStart int
	if err := pool.QueryRow(ctx, `SELECT COALESCE(MAX(history_start), 0) FROM notify_setting_history_meta WHERE id = 1`).Scan(&historyStart); err != nil {
		t.Fatalf("query notify history start: %v", err)
	}
	base := 1_700_006_400
	if historyStart > base {
		base = ((historyStart + 86399) / 86400) * 86400
	}
	previousStart := base - 86400
	period := domain.StatsPeriod{MinDate: base, MaxDate: base + 86400}
	users := NewUserStore(pool)
	owner, err := users.Create(ctx, domain.User{AccessHash: 99731, Phone: "+1888" + suffix + "55", FirstName: "RollupPeriodOwner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	member, err := users.Create(ctx, domain.User{AccessHash: 99732, Phone: "+1888" + suffix + "56", FirstName: "RollupPeriodMember"})
	if err != nil {
		t.Fatalf("create member: %v", err)
	}
	invitee, err := users.Create(ctx, domain.User{AccessHash: 99733, Phone: "+1888" + suffix + "58", FirstName: "RollupPeriodInvitee"})
	if err != nil {
		t.Fatalf("create invitee: %v", err)
	}
	if err := users.UpdateUserLanguage(ctx, member.ID, "RU-ru"); err != nil {
		t.Fatalf("set member language: %v", err)
	}
	channels := NewChannelStore(pool)
	channelIDs := make([]int64, 0, 1)
	leasePrefix := "stats_rollup_period_test_" + suffix
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM channel_stats_rollup_leases WHERE owner LIKE $1`, leasePrefix+"%")
		_, _ = pool.Exec(ctx, `DELETE FROM channels WHERE id = ANY($1::bigint[])`, channelIDs)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = ANY($1::bigint[])`, []int64{owner.ID, member.ID, invitee.ID})
	})
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "PG rollup period " + suffix, Broadcast: true,
		MemberUserIDs: []int64{member.ID}, Date: previousStart - 100,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelID := created.Channel.ID
	channelIDs = append(channelIDs, channelID)
	previousPost, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner.ID, ChannelID: channelID, RandomID: 1, Message: "previous", Date: previousStart + 100,
	})
	if err != nil {
		t.Fatalf("send previous: %v", err)
	}
	currentPost, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner.ID, ChannelID: channelID, RandomID: 2, Message: "current", Date: base + 100,
	})
	if err != nil {
		t.Fatalf("send current: %v", err)
	}
	reaction := []domain.MessageReaction{{Type: domain.MessageReactionEmoji, Emoticon: "dY`?"}}
	if _, err := channels.SetChannelMessageReactions(ctx, domain.SetChannelMessageReactionsRequest{
		UserID: owner.ID, ChannelID: channelID, MessageID: previousPost.Message.ID,
		Reactions: reaction, Date: previousStart + 200,
	}); err != nil {
		t.Fatalf("react previous: %v", err)
	}
	if _, err := channels.SetChannelMessageReactions(ctx, domain.SetChannelMessageReactionsRequest{
		UserID: owner.ID, ChannelID: channelID, MessageID: currentPost.Message.ID,
		Reactions: reaction, Date: base + 200,
	}); err != nil {
		t.Fatalf("react current: %v", err)
	}
	if _, err := channels.InviteToChannel(ctx, channelID, owner.ID, []int64{invitee.ID}, base+300); err != nil {
		t.Fatalf("invite invitee: %v", err)
	}
	if _, err := channels.EditChannelBanned(ctx, domain.EditChannelBannedRequest{
		UserID: owner.ID, ChannelID: channelID,
		Participant:  domain.Peer{Type: domain.PeerTypeUser, ID: invitee.ID},
		BannedRights: domain.ChannelBannedRights{ViewMessages: true, UntilDate: period.MaxDate + 3600},
		Date:         base + 400,
	}); err != nil {
		t.Fatalf("kick invitee: %v", err)
	}
	directCtx, directTrace := dbtrace.WithStats(ctx)
	directStats, err := channels.GetChannelStats(directCtx, domain.ChannelStatsRequest{
		ViewerUserID: owner.ID, ChannelID: channelID, Period: period,
	})
	if err != nil {
		t.Fatalf("direct stats: %v", err)
	}
	directQueries := directTrace.Snapshot().Queries
	if directStats.Messages.Current != 1 || directStats.Messages.Previous != 1 ||
		directStats.ReactionsPerPost.Current != 1 || directStats.ReactionsPerPost.Previous != 1 ||
		directStats.EnabledNotifications.Part != 2 || directStats.EnabledNotifications.Total != 2 ||
		len(directStats.Languages) != 2 || directStats.Languages[0].Language != "ru" ||
		directStats.Languages[0].Count != 1 || directStats.Languages[1].Language != domain.UnknownStatsLanguage ||
		len(directStats.TopAdmins) != 1 || directStats.TopAdmins[0] != (domain.ChannelStatsTopAdmin{UserID: owner.ID, Kicked: 1}) ||
		len(directStats.TopInviters) != 1 || directStats.TopInviters[0] != (domain.ChannelStatsTopInviter{UserID: owner.ID, Invitations: 1}) {
		t.Fatalf("direct stats = %+v", directStats)
	}
	for i, refreshPeriod := range []domain.StatsPeriod{
		{MinDate: previousStart, MaxDate: base},
		period,
	} {
		result, err := channels.RefreshChannelStatsRollups(ctx, domain.ChannelStatsRollupRefreshRequest{
			ChannelID: channelID, Period: refreshPeriod, Owner: leasePrefix + strconv.Itoa(i),
			LeaseTTL: 60, Now: base + 1000,
		})
		if err != nil || !result.Acquired || result.DaysWritten != 1 {
			t.Fatalf("refresh %+v = %+v/%v", refreshPeriod, result, err)
		}
	}
	rollups, err := channels.GetChannelStatsRollups(ctx, channelID, period)
	if err != nil || len(rollups) != 1 || !rollups[0].MuteHistoryComplete ||
		!rollups[0].ActorListsComplete || rollups[0].EnabledNotifications == nil ||
		rollups[0].EnabledNotifications.Total != 2 || len(rollups[0].AdminActors) != 1 ||
		len(rollups[0].InviterActors) != 1 {
		t.Fatalf("current rollups = %+v/%v, want notification and actor metadata", rollups, err)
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
		t.Fatalf("rollup query count = %d, direct = %d, want fewer queries on period fast path", fastQueries, directQueries)
	}
	if fastStats.Members != directStats.Members || fastStats.Messages != directStats.Messages ||
		fastStats.ReactionsPerPost != directStats.ReactionsPerPost ||
		fastStats.EnabledNotifications != directStats.EnabledNotifications ||
		len(fastStats.Languages) != len(directStats.Languages) ||
		fastStats.Languages[0] != directStats.Languages[0] ||
		fastStats.Languages[1] != directStats.Languages[1] ||
		len(fastStats.TopAdmins) != 1 || fastStats.TopAdmins[0] != directStats.TopAdmins[0] ||
		len(fastStats.TopInviters) != 1 || fastStats.TopInviters[0] != directStats.TopInviters[0] ||
		!fastStats.MuteHistoryComplete || len(fastStats.Days) != 1 ||
		fastStats.Days[0].Messages != 1 || fastStats.Days[0].Reactions != 1 {
		t.Fatalf("rollup stats = %+v, direct = %+v", fastStats, directStats)
	}

	hours := make([]int, 24)
	hours[3] = 5
	updateRollup := func(
		day int,
		dayStats domain.ChannelStatsDay,
		enabled domain.StatsPercentValue,
		admins []domain.ChannelStatsTopAdmin,
		inviters []domain.ChannelStatsTopInviter,
	) {
		t.Helper()
		raw, err := json.Marshal(domain.ChannelStatsRollupDay{
			Day:                  dayStats,
			Hours:                hours,
			MuteHistoryComplete:  true,
			EnabledNotifications: &enabled,
			ActorListsComplete:   true,
			AdminActors:          admins,
			InviterActors:        inviters,
		})
		if err != nil {
			t.Fatalf("marshal sentinel rollup: %v", err)
		}
		if _, err := pool.Exec(ctx, `
UPDATE channel_stats_daily SET rollup = $3::jsonb, updated_at = now()
WHERE channel_id = $1 AND day = $2`, channelID, day, string(raw)); err != nil {
			t.Fatalf("update sentinel rollup %d: %v", day, err)
		}
	}
	updateRollup(base, domain.ChannelStatsDay{
		Date: base, Members: 11, Messages: 13, Reactions: 17,
	}, domain.StatsPercentValue{Part: 7, Total: 11},
		[]domain.ChannelStatsTopAdmin{{UserID: 21, Deleted: 4}},
		[]domain.ChannelStatsTopInviter{{UserID: 22, Invitations: 5}})
	updateRollup(previousStart, domain.ChannelStatsDay{
		Date: previousStart, Members: 5, Messages: 6, Reactions: 8,
	}, domain.StatsPercentValue{Part: 5, Total: 6}, nil, nil)
	sentinel, err := channels.GetChannelStats(ctx, domain.ChannelStatsRequest{
		ViewerUserID: owner.ID, ChannelID: channelID, Period: period,
	})
	if err != nil {
		t.Fatalf("sentinel period stats: %v", err)
	}
	if sentinel.Members.Current != 11 || sentinel.Members.Previous != 5 ||
		sentinel.Messages.Current != 13 || sentinel.Messages.Previous != 6 ||
		sentinel.ReactionsPerPost.Current != 17.0/13.0 || sentinel.ReactionsPerPost.Previous != 8.0/6.0 ||
		sentinel.EnabledNotifications.Part != 7 || sentinel.EnabledNotifications.Total != 11 ||
		!sentinel.MuteHistoryComplete ||
		len(sentinel.TopAdmins) != 1 || sentinel.TopAdmins[0] != (domain.ChannelStatsTopAdmin{UserID: 21, Deleted: 4}) ||
		len(sentinel.TopInviters) != 1 || sentinel.TopInviters[0] != (domain.ChannelStatsTopInviter{UserID: 22, Invitations: 5}) {
		t.Fatalf("sentinel period stats = %+v", sentinel)
	}
}
