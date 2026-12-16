package memory

import (
	"context"
	"fmt"
	"testing"

	"telesrv/internal/domain"
)

func TestChannelStatsRollupsMemoryRefreshLeaseAndOverlay(t *testing.T) {
	ctx := context.Background()
	period := domain.StatsPeriod{MinDate: 1_700_006_400, MaxDate: 1_700_006_400 + 2*86400}
	channels := NewChannelStore()
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: 501, Title: "rollup broadcast", Broadcast: true, Date: period.MinDate - 100,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelID := created.Channel.ID
	if _, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: 501, ChannelID: channelID, RandomID: 1, Message: "day0", Date: period.MinDate + 100,
	}); err != nil {
		t.Fatalf("send day0 message: %v", err)
	}
	if _, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: 501, ChannelID: channelID, RandomID: 2, Message: "day1", Date: period.MinDate + 86400 + 100,
	}); err != nil {
		t.Fatalf("send day1 message: %v", err)
	}
	refreshReq := domain.ChannelStatsRollupRefreshRequest{
		ChannelID: channelID, Period: period, Owner: "worker-a", LeaseTTL: 60, Now: period.MaxDate + 10,
	}
	result, err := channels.RefreshChannelStatsRollups(ctx, refreshReq)
	if err != nil || !result.Acquired || result.DaysWritten != 2 {
		t.Fatalf("refresh = %+v/%v, want acquired with 2 days", result, err)
	}
	rollups, err := channels.GetChannelStatsRollups(ctx, channelID, period)
	if err != nil || len(rollups) != 2 {
		t.Fatalf("get rollups = %d/%v, want 2", len(rollups), err)
	}
	if rollups[0].Day.Date != period.MinDate || rollups[0].Day.Messages != 1 || len(rollups[0].Hours) != 24 ||
		rollups[1].Day.Date != period.MinDate+86400 || rollups[1].Day.Messages != 1 {
		t.Fatalf("rollups = %+v", rollups)
	}

	leaseKey := fmt.Sprintf("stats_rollup:%d:%d:%d", channelID, period.MinDate, period.MaxDate)
	channels.statsRollupLeases[leaseKey] = memoryStatsRollupLease{owner: "other", expires: 100}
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

	channels.mu.Lock()
	sentinelHours := make([]int, 24)
	sentinelHours[3] = 5
	channels.statsRollups[channelID][period.MinDate] = domain.ChannelStatsRollupDay{
		Day: domain.ChannelStatsDay{
			Date: period.MinDate, Members: 42, NewMembers: 7, Messages: 9, MutedMembers: 1,
		},
		Hours: sentinelHours,
	}
	channels.mu.Unlock()
	stats, err := channels.GetChannelStats(ctx, domain.ChannelStatsRequest{
		ViewerUserID: 501, ChannelID: channelID, Period: period,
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
	if total := stats.Weekdays[0] + stats.Weekdays[1] + stats.Weekdays[2] + stats.Weekdays[3] +
		stats.Weekdays[4] + stats.Weekdays[5] + stats.Weekdays[6]; total != 10 {
		t.Fatalf("weekdays = %+v, want weekday total 10 from rollup day messages", stats.Weekdays)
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

func TestChannelStatsRollupPeriodAggregateMemory(t *testing.T) {
	ctx := context.Background()
	base := 1_700_006_400
	previousStart := base - 86400
	period := domain.StatsPeriod{MinDate: base, MaxDate: base + 86400}
	channels := NewChannelStore()
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: 601, Title: "rollup period aggregate", Broadcast: true,
		MemberUserIDs: []int64{602}, Date: previousStart - 100,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelID := created.Channel.ID
	if _, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: 601, ChannelID: channelID, RandomID: 1, Message: "previous", Date: previousStart + 100,
	}); err != nil {
		t.Fatalf("send previous message: %v", err)
	}
	currentPost, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: 601, ChannelID: channelID, RandomID: 2, Message: "current", Date: base + 100,
	})
	if err != nil {
		t.Fatalf("send current message: %v", err)
	}
	if _, err := channels.SetChannelMessageReactions(ctx, domain.SetChannelMessageReactionsRequest{
		UserID: 602, ChannelID: channelID, MessageID: currentPost.Message.ID,
		Reactions: []domain.MessageReaction{{Type: domain.MessageReactionEmoji, Emoticon: "dY`?"}},
		Date:      base + 200,
	}); err != nil {
		t.Fatalf("react current message: %v", err)
	}
	for _, refreshPeriod := range []domain.StatsPeriod{
		{MinDate: previousStart, MaxDate: base},
		period,
	} {
		result, err := channels.RefreshChannelStatsRollups(ctx, domain.ChannelStatsRollupRefreshRequest{
			ChannelID: channelID, Period: refreshPeriod, Owner: "worker-period", LeaseTTL: 60, Now: base + 1000,
		})
		if err != nil || !result.Acquired || result.DaysWritten != 1 {
			t.Fatalf("refresh %+v = %+v/%v", refreshPeriod, result, err)
		}
	}
	rollups, err := channels.GetChannelStatsRollups(ctx, channelID, period)
	if err != nil || len(rollups) != 1 || !rollups[0].MuteHistoryComplete ||
		rollups[0].EnabledNotifications == nil || rollups[0].EnabledNotifications.Total != 2 {
		t.Fatalf("current rollups = %+v/%v, want notification metadata", rollups, err)
	}

	hours := make([]int, 24)
	hours[3] = 5
	currentEnabled := &domain.StatsPercentValue{Part: 7, Total: 11}
	previousEnabled := &domain.StatsPercentValue{Part: 5, Total: 6}
	channels.mu.Lock()
	channels.statsRollups[channelID][base] = domain.ChannelStatsRollupDay{
		Day: domain.ChannelStatsDay{
			Date: base, Members: 11, Messages: 13, Reactions: 17,
		},
		Hours:                hours,
		MuteHistoryComplete:  true,
		EnabledNotifications: currentEnabled,
	}
	channels.statsRollups[channelID][previousStart] = domain.ChannelStatsRollupDay{
		Day: domain.ChannelStatsDay{
			Date: previousStart, Members: 5, Messages: 6, Reactions: 8,
		},
		Hours:                hours,
		MuteHistoryComplete:  true,
		EnabledNotifications: previousEnabled,
	}
	channels.mu.Unlock()
	stats, err := channels.GetChannelStats(ctx, domain.ChannelStatsRequest{
		ViewerUserID: 601, ChannelID: channelID, Period: period,
	})
	if err != nil {
		t.Fatalf("get stats: %v", err)
	}
	if stats.Members.Current != 11 || stats.Members.Previous != 5 ||
		stats.Messages.Current != 13 || stats.Messages.Previous != 6 ||
		stats.ReactionsPerPost.Current != 17.0/13.0 || stats.ReactionsPerPost.Previous != 8.0/6.0 ||
		stats.EnabledNotifications.Part != 7 || stats.EnabledNotifications.Total != 11 ||
		!stats.MuteHistoryComplete {
		t.Fatalf("rollup period stats = %+v", stats)
	}
}
