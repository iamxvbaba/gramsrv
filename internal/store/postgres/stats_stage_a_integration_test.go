package postgres

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"telesrv/internal/domain"
	"telesrv/internal/observability/dbtrace"
)

func TestChannelStatsPostgresStageAStoryReactionNotify(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	suffix := randomSuffix(t)
	users := NewUserStore(pool)
	owner, err := users.Create(ctx, domain.User{AccessHash: 99101, Phone: "+1888" + suffix + "11", FirstName: "Owner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	viewer, err := users.Create(ctx, domain.User{AccessHash: 99102, Phone: "+1888" + suffix + "12", FirstName: "Viewer"})
	if err != nil {
		t.Fatalf("create viewer: %v", err)
	}
	viewer2, err := users.Create(ctx, domain.User{AccessHash: 99103, Phone: "+1888" + suffix + "13", FirstName: "Viewer2"})
	if err != nil {
		t.Fatalf("create viewer2: %v", err)
	}
	userIDs := []int64{owner.ID, viewer.ID, viewer2.ID}
	channels := NewChannelStore(pool)
	channelIDs := make([]int64, 0, 3)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM story_views WHERE owner_peer_type = 'channel' AND owner_peer_id = ANY($1::bigint[]) OR owner_peer_type = 'user' AND owner_peer_id = ANY($2::bigint[])`, channelIDs, userIDs)
		_, _ = pool.Exec(ctx, `DELETE FROM stories WHERE owner_peer_type = 'channel' AND owner_peer_id = ANY($1::bigint[]) OR owner_peer_type = 'user' AND owner_peer_id = ANY($2::bigint[])`, channelIDs, userIDs)
		_, _ = pool.Exec(ctx, `DELETE FROM notify_settings WHERE owner_user_id = ANY($1::bigint[])`, userIDs)
		_, _ = pool.Exec(ctx, `DELETE FROM channels WHERE id = ANY($1::bigint[])`, channelIDs)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = ANY($1::bigint[])`, userIDs)
	})
	period := domain.StatsPeriod{MinDate: 1_700_006_400, MaxDate: 1_700_611_200}
	source, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "PG stats story source " + suffix, Broadcast: true,
		MemberUserIDs: []int64{viewer.ID, viewer2.ID}, Date: period.MinDate - 100,
	})
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	channelIDs = append(channelIDs, source.Channel.ID)
	post, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner.ID, ChannelID: source.Channel.ID, RandomID: 1, Message: "current", Date: period.MinDate + 10,
	})
	if err != nil {
		t.Fatalf("send post: %v", err)
	}
	if _, err := channels.GetChannelMessageViews(ctx, domain.ChannelMessageViewsRequest{
		UserID: viewer.ID, ChannelID: source.Channel.ID, IDs: []int{post.Message.ID}, Increment: true, Date: period.MinDate + 86400 + 100,
	}); err != nil {
		t.Fatalf("view post: %v", err)
	}
	reactionDay := period.MinDate + 2*86400 + 100
	if _, err := channels.SetChannelMessageReactions(ctx, domain.SetChannelMessageReactionsRequest{
		UserID: viewer.ID, ChannelID: source.Channel.ID, MessageID: post.Message.ID,
		Reactions: []domain.MessageReaction{{Type: domain.MessageReactionEmoji, Emoticon: "👍"}}, Date: reactionDay,
	}); err != nil {
		t.Fatalf("react post: %v", err)
	}
	destCreated, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "PG story dest " + suffix, Broadcast: true, Date: period.MinDate + 40,
	})
	if err != nil {
		t.Fatalf("create dest: %v", err)
	}
	channelIDs = append(channelIDs, destCreated.Channel.ID)
	destination, err := channels.UpdateUsername(ctx, domain.UpdateChannelUsernameRequest{
		UserID: owner.ID, ChannelID: destCreated.Channel.ID, Username: "pgsa" + suffix,
	})
	if err != nil {
		t.Fatalf("make dest public: %v", err)
	}
	shareDay := period.MinDate + 3*86400 + 100
	if _, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner.ID, ChannelID: destination.ID, RandomID: 2, Message: "forward", Date: shareDay,
		Forward: &domain.MessageForward{
			From: domain.Peer{Type: domain.PeerTypeChannel, ID: source.Channel.ID}, Date: post.Message.Date, ChannelPost: post.Message.ID,
		},
	}); err != nil {
		t.Fatalf("send forward: %v", err)
	}

	storyStore := NewStoryStore(pool)
	channelPeer := domain.Peer{Type: domain.PeerTypeChannel, ID: source.Channel.ID}
	story, err := storyStore.CreateStory(ctx, domain.StoryCreateRequest{
		Owner: channelPeer, RandomID: 501, Date: period.MinDate + 20, Period: 7 * 86400, Public: true,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto},
	})
	if err != nil {
		t.Fatalf("create channel story: %v", err)
	}
	if _, err := storyStore.IncrementViews(ctx, viewer2.ID, channelPeer, []int{story.Story.ID}, period.MinDate+86400+200); err != nil {
		t.Fatalf("view story: %v", err)
	}
	if _, err := storyStore.SetReaction(ctx, viewer2.ID, channelPeer, story.Story.ID,
		&domain.MessageReaction{Type: domain.MessageReactionEmoji, Emoticon: "🔥"}, period.MinDate+2*86400+200); err != nil {
		t.Fatalf("react story: %v", err)
	}
	if _, err := storyStore.CreateStory(ctx, domain.StoryCreateRequest{
		Owner: domain.Peer{Type: domain.PeerTypeUser, ID: viewer.ID}, RandomID: 502, Date: period.MinDate + 3*86400 + 200,
		Period: 7 * 86400, Public: true, Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto},
		Forward: &domain.StoryForward{Source: channelPeer, From: channelPeer, StoryID: story.Story.ID},
	}); err != nil {
		t.Fatalf("create public repost: %v", err)
	}
	if _, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner.ID, ChannelID: destination.ID, RandomID: 3, Message: "story share", Date: period.MinDate + 4*86400 + 200,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindStory, Story: &domain.MessageStory{
			Peer: channelPeer, ID: story.Story.ID,
		}},
	}); err != nil {
		t.Fatalf("send story message forward: %v", err)
	}

	passwords := NewPasswordStore(pool)
	muteUntil := period.MaxDate + 3600
	zero := 0
	if err := passwords.SaveNotifySettingsAt(ctx, viewer.ID, domain.NotifyScope{Kind: domain.NotifyScopeBroadcasts}, domain.PeerNotifySettings{MuteUntil: &muteUntil}, period.MinDate+100); err != nil {
		t.Fatalf("save category mute: %v", err)
	}
	if err := passwords.SaveNotifySettingsAt(ctx, viewer2.ID, domain.NotifyScope{Kind: domain.NotifyScopeBroadcasts}, domain.PeerNotifySettings{MuteUntil: &muteUntil}, period.MinDate+100); err != nil {
		t.Fatalf("save category mute viewer2: %v", err)
	}
	if err := passwords.SaveNotifySettingsAt(ctx, viewer2.ID, domain.NotifyScope{Kind: domain.NotifyScopePeer, Peer: channelPeer}, domain.PeerNotifySettings{MuteUntil: &zero}, period.MinDate+200); err != nil {
		t.Fatalf("save peer unmute: %v", err)
	}

	stats, err := channels.GetChannelStats(ctx, domain.ChannelStatsRequest{
		ViewerUserID: owner.ID, ChannelID: source.Channel.ID, Period: period,
	})
	if err != nil {
		t.Fatalf("get stats: %v", err)
	}
	if stats.ReactionsPerPost.Current != 1 || stats.SharesPerPost.Current != 1 {
		t.Fatalf("reactions/shares per post = %+v / %+v", stats.ReactionsPerPost, stats.SharesPerPost)
	}
	if stats.EnabledNotifications.Part != 2 || stats.EnabledNotifications.Total != 3 {
		t.Fatalf("enabled notifications = %+v, want 2/3", stats.EnabledNotifications)
	}
	if stats.ViewsPerStory.Current != 1 || stats.SharesPerStory.Current != 2 || stats.ReactionsPerStory.Current != 1 {
		t.Fatalf("story metrics = views %+v shares %+v reactions %+v", stats.ViewsPerStory, stats.SharesPerStory, stats.ReactionsPerStory)
	}
	dayMap := make(map[int]domain.ChannelStatsDay, len(stats.Days))
	for _, day := range stats.Days {
		dayMap[day.Date] = day
	}
	reactionKey := pgStatsDay(reactionDay)
	if got := dayMap[reactionKey].Reactions; got != 1 {
		t.Fatalf("reaction event day reactions = %d, want 1", got)
	}
	if got := dayMap[pgStatsDay(period.MinDate+10)].Reactions; got != 0 {
		t.Fatalf("post day reactions = %d, want 0", got)
	}
	if got := dayMap[pgStatsDay(shareDay)].Shares; got != 1 {
		t.Fatalf("share event day shares = %d, want 1", got)
	}
	if dayMap[pgStatsDay(period.MinDate+86400+200)].StoryViews != 1 ||
		dayMap[pgStatsDay(period.MinDate+2*86400+200)].StoryViews != 0 ||
		dayMap[pgStatsDay(period.MinDate+2*86400+200)].StoryReactions != 1 ||
		dayMap[pgStatsDay(period.MinDate+3*86400+200)].StoryShares != 1 ||
		dayMap[pgStatsDay(period.MinDate+4*86400+200)].StoryShares != 1 {
		t.Fatalf("story interaction days = %+v", stats.Days)
	}
	if len(stats.RecentStories) != 1 || stats.RecentStories[0].Views != 1 ||
		stats.RecentStories[0].Forwards != 2 || stats.RecentStories[0].Reactions != 1 {
		t.Fatalf("recent stories = %+v", stats.RecentStories)
	}
	if stats.TopHours[parseHour(period.MinDate+86400+100)] != 1 {
		t.Fatalf("broadcast view top hours = %v", stats.TopHours)
	}
}

func parseHour(date int) int { return (date % 86400) / 3600 }

func TestChannelStatsPostgresStageAMegagroupActionsKindsHours(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	suffix := randomSuffix(t)
	users := NewUserStore(pool)
	owner, err := users.Create(ctx, domain.User{AccessHash: 99201, Phone: "+1888" + suffix + "21", FirstName: "Owner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	member, err := users.Create(ctx, domain.User{AccessHash: 99202, Phone: "+1888" + suffix + "22", FirstName: "Member"})
	if err != nil {
		t.Fatalf("create member: %v", err)
	}
	invitee, err := users.Create(ctx, domain.User{AccessHash: 99203, Phone: "+1888" + suffix + "23", FirstName: "Invitee"})
	if err != nil {
		t.Fatalf("create invitee: %v", err)
	}
	userIDs := []int64{owner.ID, member.ID, invitee.ID}
	channels := NewChannelStore(pool)
	channelIDs := make([]int64, 0, 1)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM channels WHERE id = ANY($1::bigint[])`, channelIDs)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = ANY($1::bigint[])`, userIDs)
	})
	period := domain.StatsPeriod{MinDate: 1_700_006_400, MaxDate: 1_700_611_200}
	group, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "PG stats group " + suffix, Megagroup: true,
		MemberUserIDs: []int64{member.ID}, Date: period.MinDate - 100,
	})
	if err != nil {
		t.Fatalf("create megagroup: %v", err)
	}
	channelIDs = append(channelIDs, group.Channel.ID)
	t0 := period.MinDate + 2*3600
	t1 := period.MinDate + 86400 + 5*3600
	t2 := period.MinDate + 2*86400 + 7*3600
	text, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner.ID, ChannelID: group.Channel.ID, RandomID: 1, Message: "hello", Date: t0,
	})
	if err != nil {
		t.Fatalf("send text: %v", err)
	}
	if _, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner.ID, ChannelID: group.Channel.ID, RandomID: 2, Message: "photo", Date: t0 + 60,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto},
	}); err != nil {
		t.Fatalf("send photo: %v", err)
	}
	toDelete, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner.ID, ChannelID: group.Channel.ID, RandomID: 3, Message: "delete me", Date: t0 + 120,
	})
	if err != nil {
		t.Fatalf("send delete target: %v", err)
	}
	if _, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: member.ID, ChannelID: group.Channel.ID, RandomID: 4, Message: "member text", Date: t1,
	}); err != nil {
		t.Fatalf("send member text: %v", err)
	}
	if _, err := channels.InviteToChannel(ctx, group.Channel.ID, owner.ID, []int64{invitee.ID}, t1); err != nil {
		t.Fatalf("invite invitee: %v", err)
	}
	if _, err := channels.EditChannelMessage(ctx, domain.EditChannelMessageRequest{
		UserID: owner.ID, ChannelID: group.Channel.ID, ID: text.Message.ID, Message: "edited", EditDate: t2,
	}); err != nil {
		t.Fatalf("edit text: %v", err)
	}
	if _, err := channels.DeleteChannelMessages(ctx, domain.DeleteChannelMessagesRequest{
		UserID: owner.ID, ChannelID: group.Channel.ID, IDs: []int{toDelete.Message.ID}, Date: t2 + 60,
	}); err != nil {
		t.Fatalf("delete target: %v", err)
	}
	if _, err := channels.EditChannelBanned(ctx, domain.EditChannelBannedRequest{
		UserID: owner.ID, ChannelID: group.Channel.ID,
		Participant:  domain.Peer{Type: domain.PeerTypeUser, ID: invitee.ID},
		BannedRights: domain.ChannelBannedRights{ViewMessages: true, UntilDate: period.MaxDate + 3600},
		Date:         t2 + 120,
	}); err != nil {
		t.Fatalf("kick invitee: %v", err)
	}
	stats, err := channels.GetChannelStats(ctx, domain.ChannelStatsRequest{
		ViewerUserID: owner.ID, ChannelID: group.Channel.ID, Period: period,
	})
	if err != nil {
		t.Fatalf("get stats: %v", err)
	}
	dayMap := make(map[int]domain.ChannelStatsDay, len(stats.Days))
	for _, day := range stats.Days {
		dayMap[day.Date] = day
	}
	kinds := make(map[string]int)
	for _, day := range stats.Days {
		for _, item := range day.MessageKinds {
			kinds[item.Kind] += item.Count
		}
	}
	if kinds["text"] != 2 || kinds["photo"] != 1 || kinds["service"] < 1 {
		t.Fatalf("message kinds = %v", kinds)
	}
	if dayMap[pgStatsDay(t2)].ActionsEdited != 1 || dayMap[pgStatsDay(t2+60)].ActionsDeleted != 1 ||
		dayMap[pgStatsDay(t2+120)].ActionsBlocked != 1 {
		t.Fatalf("action days = %+v", stats.Days)
	}
	if len(stats.TopAdmins) != 1 || stats.TopAdmins[0].UserID != owner.ID ||
		stats.TopAdmins[0].Deleted != 1 || stats.TopAdmins[0].Kicked != 1 {
		t.Fatalf("top admins = %+v", stats.TopAdmins)
	}
	if len(stats.TopInviters) != 1 || stats.TopInviters[0].UserID != owner.ID || stats.TopInviters[0].Invitations != 1 {
		t.Fatalf("top inviters = %+v", stats.TopInviters)
	}
	if stats.TopHours[2] != 2 || stats.TopHours[5] != 1 {
		t.Fatalf("top hours = %v", stats.TopHours)
	}
	weekdayTotal := 0
	for _, value := range stats.Weekdays {
		weekdayTotal += value
	}
	if weekdayTotal != 3 {
		t.Fatalf("weekday total = %d, want 3 (%v)", weekdayTotal, stats.Weekdays)
	}
}

func TestChannelStatsPostgresQueryBudgetIndependentOfMessageCount(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	suffix := randomSuffix(t)
	users := NewUserStore(pool)
	owner, err := users.Create(ctx, domain.User{AccessHash: 99451, Phone: "+1888" + suffix + "45", FirstName: "BudgetOwner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	channels := NewChannelStore(pool)
	channelIDs := make([]int64, 0, 1)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM channels WHERE id = ANY($1::bigint[])`, channelIDs)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, owner.ID)
	})
	period := domain.StatsPeriod{MinDate: 1_700_006_400, MaxDate: 1_700_006_400 + 7*86400}
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "PG stats budget " + suffix, Broadcast: true, Date: period.MinDate - 100,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelID := created.Channel.ID
	channelIDs = append(channelIDs, channelID)
	if _, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner.ID, ChannelID: channelID, RandomID: 1, Message: "seed", Date: period.MinDate + 100,
	}); err != nil {
		t.Fatalf("send seed message: %v", err)
	}
	measureQueries := func() int64 {
		t.Helper()
		traceCtx, trace := dbtrace.WithStats(ctx)
		stats, err := channels.GetChannelStats(traceCtx, domain.ChannelStatsRequest{
			ViewerUserID: owner.ID, ChannelID: channelID, Period: period,
		})
		if err != nil {
			t.Fatalf("get stats: %v", err)
		}
		if stats.Messages.Current < 1 {
			t.Fatalf("stats messages = %+v", stats.Messages)
		}
		return trace.Snapshot().Queries
	}
	baseQueries := measureQueries()
	if baseQueries <= 0 || baseQueries > 50 {
		t.Fatalf("base stats query count = %d, want bounded 1..50", baseQueries)
	}
	for i := 0; i < 40; i++ {
		if _, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
			UserID: owner.ID, ChannelID: channelID, RandomID: int64(100 + i),
			Message: "bulk", Date: period.MinDate + 1000 + i,
		}); err != nil {
			t.Fatalf("send bulk message %d: %v", i, err)
		}
	}
	budgetQueries := measureQueries()
	if budgetQueries != baseQueries {
		t.Fatalf("stats query count grew with message volume: base=%d bulk=%d, want constant bounded query count",
			baseQueries, budgetQueries)
	}
}

func TestChannelStatsPostgresJoinSources(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	suffix := randomSuffix(t)
	users := NewUserStore(pool)
	userIDs := make([]int64, 0, 5)
	createUser := func(label string, accessHash int64, offset int) domain.User {
		t.Helper()
		user, err := users.Create(ctx, domain.User{
			AccessHash: accessHash,
			Phone:      fmt.Sprintf("+1899%s%02d", suffix, offset),
			FirstName:  label,
		})
		if err != nil {
			t.Fatalf("create %s: %v", label, err)
		}
		userIDs = append(userIDs, user.ID)
		return user
	}
	owner := createUser("SourceOwner", 99501, 1)
	added := createUser("SourceAdminAdd", 99502, 2)
	searcher := createUser("SourceSearch", 99503, 3)
	invited := createUser("SourceInvite", 99504, 4)
	requester := createUser("SourceRequest", 99505, 5)
	channels := NewChannelStore(pool)
	channelIDs := make([]int64, 0, 1)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM channels WHERE id = ANY($1::bigint[])`, channelIDs)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = ANY($1::bigint[])`, userIDs)
	})
	period := domain.StatsPeriod{MinDate: 1_700_006_400, MaxDate: 1_700_006_400 + 7*86400}
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "PG join sources " + suffix, Megagroup: true, Date: period.MinDate - 100,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelIDs = append(channelIDs, created.Channel.ID)
	if _, err := channels.UpdateUsername(ctx, domain.UpdateChannelUsernameRequest{
		UserID: owner.ID, ChannelID: created.Channel.ID, Username: "pgjs" + suffix,
	}); err != nil {
		t.Fatalf("make channel public: %v", err)
	}
	adminDay := period.MinDate + 100
	if _, err := channels.InviteToChannel(ctx, created.Channel.ID, owner.ID, []int64{added.ID}, adminDay); err != nil {
		t.Fatalf("admin add: %v", err)
	}
	searchDay := period.MinDate + 86400 + 100
	if _, err := channels.JoinChannel(ctx, created.Channel.ID, searcher.ID, searchDay); err != nil {
		t.Fatalf("public search join: %v", err)
	}
	invite, err := channels.ExportInvite(ctx, domain.ExportChannelInviteRequest{
		UserID: owner.ID, ChannelID: created.Channel.ID, Date: period.MinDate + 2*86400 + 50,
	})
	if err != nil {
		t.Fatalf("export invite: %v", err)
	}
	inviteDay := period.MinDate + 2*86400 + 100
	if _, err := channels.ImportInvite(ctx, domain.ImportChannelInviteRequest{
		UserID: invited.ID, Hash: invite.Invite.Hash, Date: inviteDay,
	}); err != nil {
		t.Fatalf("invite link join: %v", err)
	}
	if _, err := channels.SetJoinRequest(ctx, owner.ID, created.Channel.ID, true); err != nil {
		t.Fatalf("enable join request: %v", err)
	}
	if _, err := channels.JoinChannel(ctx, created.Channel.ID, requester.ID, period.MinDate+3*86400+50); !errors.Is(err, domain.ErrInviteRequestSent) {
		t.Fatalf("join request err = %v, want ErrInviteRequestSent", err)
	}
	requestDay := period.MinDate + 3*86400 + 100
	if _, err := channels.HideChatJoinRequest(ctx, domain.HideChannelJoinRequestRequest{
		UserID: owner.ID, ChannelID: created.Channel.ID, TargetUserID: requester.ID, Approved: true, Date: requestDay,
	}); err != nil {
		t.Fatalf("approve join request: %v", err)
	}
	stats, err := channels.GetChannelStats(ctx, domain.ChannelStatsRequest{
		ViewerUserID: owner.ID, ChannelID: created.Channel.ID, Period: period,
	})
	if err != nil {
		t.Fatalf("get stats: %v", err)
	}
	dayMap := make(map[int]domain.ChannelStatsDay, len(stats.Days))
	for _, day := range stats.Days {
		dayMap[day.Date] = day
	}
	want := map[int]domain.ChannelStatsSourceCount{
		pgStatsDay(adminDay):   {Source: domain.ChannelMemberSourceAdminAdd, Count: 1},
		pgStatsDay(searchDay):  {Source: domain.ChannelMemberSourceSearch, Count: 1},
		pgStatsDay(inviteDay):  {Source: domain.ChannelMemberSourceInviteLink, Count: 1},
		pgStatsDay(requestDay): {Source: domain.ChannelMemberSourceJoinRequest, Count: 1},
	}
	for day, expected := range want {
		got := dayMap[day].NewSources
		if len(got) != 1 || got[0] != expected {
			t.Fatalf("day %d new sources = %+v, want [%+v]", day, got, expected)
		}
	}
	if len(stats.TopInviters) != 1 || stats.TopInviters[0].UserID != owner.ID || stats.TopInviters[0].Invitations != 3 {
		t.Fatalf("top inviters = %+v, want owner with 3 attributed joins (admin add, invite link, join request)", stats.TopInviters)
	}
}

func TestChannelStatsPostgresMembershipExitAndRejoinLedger(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	suffix := randomSuffix(t)
	users := NewUserStore(pool)
	owner, err := users.Create(ctx, domain.User{AccessHash: 99601, Phone: "+1898" + suffix + "51", FirstName: "LedgerOwner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	member, err := users.Create(ctx, domain.User{AccessHash: 99602, Phone: "+1898" + suffix + "52", FirstName: "LedgerMember"})
	if err != nil {
		t.Fatalf("create member: %v", err)
	}
	added, err := users.Create(ctx, domain.User{AccessHash: 99603, Phone: "+1898" + suffix + "53", FirstName: "LedgerAdded"})
	if err != nil {
		t.Fatalf("create added: %v", err)
	}
	promoted, err := users.Create(ctx, domain.User{AccessHash: 99604, Phone: "+1898" + suffix + "54", FirstName: "LedgerPromoted"})
	if err != nil {
		t.Fatalf("create promoted: %v", err)
	}
	userIDs := []int64{owner.ID, member.ID, added.ID, promoted.ID}
	channels := NewChannelStore(pool)
	channelIDs := make([]int64, 0, 1)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM channels WHERE id = ANY($1::bigint[])`, channelIDs)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = ANY($1::bigint[])`, userIDs)
	})
	period := domain.StatsPeriod{MinDate: 1_700_006_400, MaxDate: 1_700_006_400 + 7*86400}
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "PG membership ledger " + suffix, Megagroup: true,
		MemberUserIDs: []int64{member.ID}, Date: period.MinDate - 100,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelID := created.Channel.ID
	channelIDs = append(channelIDs, channelID)
	addedDay := period.MinDate + 86400 + 100
	if _, err := channels.InviteToChannel(ctx, channelID, owner.ID, []int64{added.ID}, addedDay); err != nil {
		t.Fatalf("admin add: %v", err)
	}
	leaveDay := period.MinDate + 2*86400 + 100
	if _, err := channels.LeaveChannel(ctx, channelID, member.ID, leaveDay); err != nil {
		t.Fatalf("leave: %v", err)
	}
	rejoinDay := period.MinDate + 3*86400 + 100
	if _, err := channels.JoinChannel(ctx, channelID, member.ID, rejoinDay); err != nil {
		t.Fatalf("rejoin: %v", err)
	}
	kickDay := period.MinDate + 4*86400 + 100
	if _, err := channels.EditChannelBanned(ctx, domain.EditChannelBannedRequest{
		UserID: owner.ID, ChannelID: channelID,
		Participant:  domain.Peer{Type: domain.PeerTypeUser, ID: added.ID},
		BannedRights: domain.ChannelBannedRights{ViewMessages: true, UntilDate: period.MaxDate + 3600},
		Date:         kickDay,
	}); err != nil {
		t.Fatalf("kick: %v", err)
	}
	promoteDay := period.MinDate + 5*86400 + 100
	if _, err := channels.EditChannelAdmin(ctx, domain.EditChannelAdminRequest{
		UserID: owner.ID, ChannelID: channelID, MemberID: promoted.ID,
		AdminRights: domain.ChannelAdminRights{PostMessages: true}, Date: promoteDay,
	}); err != nil {
		t.Fatalf("promote non-member: %v", err)
	}
	finalLeaveDay := period.MinDate + 6*86400 + 100
	if _, err := channels.LeaveChannel(ctx, channelID, member.ID, finalLeaveDay); err != nil {
		t.Fatalf("final leave: %v", err)
	}
	stats, err := channels.GetChannelStats(ctx, domain.ChannelStatsRequest{
		ViewerUserID: owner.ID, ChannelID: channelID, Period: period,
	})
	if err != nil {
		t.Fatalf("get stats: %v", err)
	}
	if stats.Members.Previous != 2 || stats.Members.Current != 2 {
		t.Fatalf("members previous/current = %+v, want 2/2", stats.Members)
	}
	dayMap := make(map[int]domain.ChannelStatsDay, len(stats.Days))
	for _, day := range stats.Days {
		dayMap[day.Date] = day
	}
	type wantDay struct {
		members int
		new     int
		source  domain.ChannelMemberSource
	}
	want := map[int]wantDay{
		pgStatsDay(period.MinDate): {members: 2, new: 0},
		pgStatsDay(addedDay):       {members: 3, new: 1, source: domain.ChannelMemberSourceAdminAdd},
		pgStatsDay(leaveDay):       {members: 2, new: 0},
		pgStatsDay(rejoinDay):      {members: 3, new: 1, source: domain.ChannelMemberSourceSearch},
		pgStatsDay(kickDay):        {members: 2, new: 0},
		pgStatsDay(promoteDay):     {members: 3, new: 1, source: domain.ChannelMemberSourceAdminAdd},
		pgStatsDay(finalLeaveDay):  {members: 2, new: 0},
	}
	for day, expected := range want {
		got := dayMap[day]
		if got.Members != expected.members || got.NewMembers != expected.new {
			t.Fatalf("day %d members/new = %d/%d, want %d/%d", day, got.Members, got.NewMembers, expected.members, expected.new)
		}
		if expected.source != "" {
			if len(got.NewSources) != 1 || got.NewSources[0].Source != expected.source || got.NewSources[0].Count != 1 {
				t.Fatalf("day %d sources = %+v, want [%+v]", day, got.NewSources, expected.source)
			}
		}
	}
	var leaveCount, kickCount int
	if err := pool.QueryRow(ctx, `
SELECT
  count(*) FILTER (WHERE event_type = 'leave')::int,
  count(*) FILTER (WHERE event_type = 'kick')::int
FROM channel_member_events
WHERE channel_id = $1`, channelID).Scan(&leaveCount, &kickCount); err != nil {
		t.Fatalf("query ledger exit counts: %v", err)
	}
	if leaveCount != 2 || kickCount != 1 {
		t.Fatalf("ledger exit counts leave=%d kick=%d, want 2/1", leaveCount, kickCount)
	}
}

func TestChannelStatsPostgresMuteHistoryReplay(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	suffix := randomSuffix(t)
	var historyStart int
	if err := pool.QueryRow(ctx, `SELECT COALESCE(MAX(history_start), 0) FROM notify_setting_history_meta WHERE id = 1`).Scan(&historyStart); err != nil {
		t.Fatalf("query notify history start: %v", err)
	}
	base := 1_700_006_400
	if historyStart > base {
		base = historyStart
	}
	period := domain.StatsPeriod{MinDate: base, MaxDate: base + 7*86400}
	users := NewUserStore(pool)
	owner, err := users.Create(ctx, domain.User{AccessHash: 99701, Phone: "+1897" + suffix + "61", FirstName: "MuteOwner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	memberA, err := users.Create(ctx, domain.User{AccessHash: 99702, Phone: "+1897" + suffix + "62", FirstName: "MuteA"})
	if err != nil {
		t.Fatalf("create memberA: %v", err)
	}
	memberB, err := users.Create(ctx, domain.User{AccessHash: 99703, Phone: "+1897" + suffix + "63", FirstName: "MuteB"})
	if err != nil {
		t.Fatalf("create memberB: %v", err)
	}
	userIDs := []int64{owner.ID, memberA.ID, memberB.ID}
	channels := NewChannelStore(pool)
	passwords := NewPasswordStore(pool)
	channelIDs := make([]int64, 0, 1)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM notify_setting_events WHERE owner_user_id = ANY($1::bigint[])`, userIDs)
		_, _ = pool.Exec(ctx, `DELETE FROM notify_settings WHERE owner_user_id = ANY($1::bigint[])`, userIDs)
		_, _ = pool.Exec(ctx, `DELETE FROM channels WHERE id = ANY($1::bigint[])`, channelIDs)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = ANY($1::bigint[])`, userIDs)
	})
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "PG mute history " + suffix, Broadcast: true,
		MemberUserIDs: []int64{memberA.ID, memberB.ID}, Date: period.MinDate - 100,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelID := created.Channel.ID
	channelIDs = append(channelIDs, channelID)
	peer := domain.Peer{Type: domain.PeerTypeChannel, ID: channelID}
	category := domain.NotifyScope{Kind: domain.NotifyScopeBroadcasts}
	untilDay3 := period.MinDate + 3*86400
	untilAfterPeriod := period.MaxDate + 3600
	zero := 0
	if err := passwords.SaveNotifySettingsAt(ctx, memberA.ID, category, domain.PeerNotifySettings{MuteUntil: &untilDay3}, period.MinDate+86400+100); err != nil {
		t.Fatalf("mute memberA: %v", err)
	}
	if err := passwords.SaveNotifySettingsAt(ctx, memberB.ID, category, domain.PeerNotifySettings{MuteUntil: &untilAfterPeriod}, period.MinDate+86400+100); err != nil {
		t.Fatalf("mute memberB: %v", err)
	}
	if err := passwords.SaveNotifySettingsAt(ctx, memberB.ID, domain.NotifyScope{Kind: domain.NotifyScopePeer, Peer: peer}, domain.PeerNotifySettings{MuteUntil: &zero}, period.MinDate+4*86400+100); err != nil {
		t.Fatalf("unmute memberB peer: %v", err)
	}
	if err := passwords.SaveNotifySettingsAt(ctx, memberA.ID, category, domain.PeerNotifySettings{MuteUntil: &untilAfterPeriod}, period.MinDate+5*86400+100); err != nil {
		t.Fatalf("re-mute memberA: %v", err)
	}
	if err := passwords.ResetNotifySettingsAt(ctx, memberA.ID, period.MinDate+6*86400+100); err != nil {
		t.Fatalf("reset memberA: %v", err)
	}
	// A post-period setting changes current state but must not rewrite the
	// historical period-end EnabledNotifications snapshot.
	if err := passwords.SaveNotifySettingsAt(ctx, memberA.ID, category, domain.PeerNotifySettings{MuteUntil: &untilAfterPeriod}, period.MaxDate+100); err != nil {
		t.Fatalf("post-period mute memberA: %v", err)
	}
	stats, err := channels.GetChannelStats(ctx, domain.ChannelStatsRequest{
		ViewerUserID: owner.ID, ChannelID: channelID, Period: period,
	})
	if err != nil {
		t.Fatalf("get stats: %v", err)
	}
	if !stats.MuteHistoryComplete {
		t.Fatal("postgres mute history should be complete for the chosen period")
	}
	if stats.EnabledNotifications.Part != 3 || stats.EnabledNotifications.Total != 3 {
		t.Fatalf("enabled notifications = %+v, want historical period-end 3/3", stats.EnabledNotifications)
	}
	dayMap := make(map[int]domain.ChannelStatsDay, len(stats.Days))
	for _, day := range stats.Days {
		dayMap[day.Date] = day
	}
	want := []int{0, 2, 2, 1, 0, 1, 0}
	for i, expected := range want {
		day := pgStatsDay(period.MinDate + i*86400)
		if got := dayMap[day].MutedMembers; got != expected {
			t.Fatalf("day %d muted members = %d, want %d", i, got, expected)
		}
	}
}

func TestChannelStatsPostgresViewSourceAttribution(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	suffix := randomSuffix(t)
	users := NewUserStore(pool)
	owner, err := users.Create(ctx, domain.User{AccessHash: 99801, Phone: "+1896" + suffix + "71", FirstName: "ViewOwner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	viewerA, err := users.Create(ctx, domain.User{AccessHash: 99802, Phone: "+1896" + suffix + "72", FirstName: "ViewA"})
	if err != nil {
		t.Fatalf("create viewerA: %v", err)
	}
	viewerB, err := users.Create(ctx, domain.User{AccessHash: 99803, Phone: "+1896" + suffix + "73", FirstName: "ViewB"})
	if err != nil {
		t.Fatalf("create viewerB: %v", err)
	}
	userIDs := []int64{owner.ID, viewerA.ID, viewerB.ID}
	channels := NewChannelStore(pool)
	channelIDs := make([]int64, 0, 1)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM channels WHERE id = ANY($1::bigint[])`, channelIDs)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = ANY($1::bigint[])`, userIDs)
	})
	period := domain.StatsPeriod{MinDate: 1_700_006_400, MaxDate: 1_700_006_400 + 7*86400}
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "PG view sources " + suffix, Broadcast: true,
		MemberUserIDs: []int64{viewerA.ID, viewerB.ID}, Date: period.MinDate - 100,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelID := created.Channel.ID
	channelIDs = append(channelIDs, channelID)
	post, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner.ID, ChannelID: channelID, RandomID: 1, Message: "view me", Date: period.MinDate + 50,
	})
	if err != nil {
		t.Fatalf("send post: %v", err)
	}
	day0 := period.MinDate + 100
	day1 := period.MinDate + 86400 + 100
	if _, err := channels.GetChannelMessageViews(ctx, domain.ChannelMessageViewsRequest{
		UserID: viewerA.ID, ChannelID: channelID, IDs: []int{post.Message.ID}, Increment: true, Date: day0,
		Source: domain.ChannelMessageViewSourceChannelHistory,
	}); err != nil {
		t.Fatalf("viewerA view: %v", err)
	}
	if _, err := channels.GetChannelMessageViews(ctx, domain.ChannelMessageViewsRequest{
		UserID: viewerB.ID, ChannelID: channelID, IDs: []int{post.Message.ID}, Increment: true, Date: day0,
		Source: domain.ChannelMessageViewSourceSearch,
	}); err != nil {
		t.Fatalf("viewerB view: %v", err)
	}
	if _, err := channels.GetChannelMessageViews(ctx, domain.ChannelMessageViewsRequest{
		UserID: viewerA.ID, ChannelID: channelID, IDs: []int{post.Message.ID}, Increment: true, Date: day1,
		Source: domain.ChannelMessageViewSourceForward,
	}); err != nil {
		t.Fatalf("duplicate viewerA view: %v", err)
	}
	stats, err := channels.GetChannelStats(ctx, domain.ChannelStatsRequest{
		ViewerUserID: owner.ID, ChannelID: channelID, Period: period,
	})
	if err != nil {
		t.Fatalf("get stats: %v", err)
	}
	dayMap := make(map[int]domain.ChannelStatsDay, len(stats.Days))
	for _, day := range stats.Days {
		dayMap[day.Date] = day
	}
	got0 := dayMap[pgStatsDay(day0)]
	if got0.Views != 2 || len(got0.ViewSources) != 2 ||
		got0.ViewSources[0] != (domain.ChannelStatsViewSourceCount{Source: domain.ChannelMessageViewSourceChannelHistory, Count: 1}) ||
		got0.ViewSources[1] != (domain.ChannelStatsViewSourceCount{Source: domain.ChannelMessageViewSourceSearch, Count: 1}) {
		t.Fatalf("day0 view sources = %+v", got0.ViewSources)
	}
	if got1 := dayMap[pgStatsDay(day1)]; got1.Views != 0 || len(got1.ViewSources) != 0 {
		t.Fatalf("day1 view sources = %+v, want none after duplicate first-view attempt", got1)
	}
}

func TestPollStatsPostgresVoteEventHistory(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	suffix := randomSuffix(t)
	users := NewUserStore(pool)
	owner, err := users.Create(ctx, domain.User{AccessHash: 99301, Phone: "+1888" + suffix + "31", FirstName: "PollOwner"})
	if err != nil {
		t.Fatalf("create poll owner: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, owner.ID)
	})
	pollID := time.Now().UnixNano()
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
	period := domain.StatsPeriod{MinDate: 1_700_006_400, MaxDate: 1_700_611_200}
	voter1, voter2 := int64(880001), int64(880002)
	if err := applyPollVote(ctx, pool, def, voter1, [][]byte{[]byte("a")}, period.MinDate+100); err != nil {
		t.Fatalf("vote voter1: %v", err)
	}
	if err := applyPollVote(ctx, pool, def, voter2, [][]byte{[]byte("b")}, period.MinDate+86400+100); err != nil {
		t.Fatalf("vote voter2: %v", err)
	}
	if err := applyPollVote(ctx, pool, def, voter1, [][]byte{[]byte("b")}, period.MinDate+2*86400+100); err != nil {
		t.Fatalf("revote voter1: %v", err)
	}
	if err := applyPollVote(ctx, pool, def, voter2, nil, period.MinDate+3*86400+100); err != nil {
		t.Fatalf("retract voter2: %v", err)
	}
	stats, err := polls.GetPollStats(ctx, domain.PollStatsRequest{PollID: pollID, Period: period})
	if err != nil {
		t.Fatalf("get poll stats: %v", err)
	}
	dayMap := make(map[int]domain.ChannelStatsDay, len(stats.Days))
	for _, day := range stats.Days {
		dayMap[day.Date] = day
	}
	if dayMap[pgStatsDay(period.MinDate+100)].Votes != 1 ||
		dayMap[pgStatsDay(period.MinDate+86400+100)].Votes != 1 ||
		dayMap[pgStatsDay(period.MinDate+2*86400+100)].Votes != 1 ||
		dayMap[pgStatsDay(period.MinDate+3*86400+100)].Votes != 0 {
		t.Fatalf("poll stats days = %+v", stats.Days)
	}
	var voteEvents, retractEvents int
	if err := pool.QueryRow(ctx, `
SELECT
  count(*) FILTER (WHERE event_type = 'vote')::int,
  count(*) FILTER (WHERE event_type = 'retract')::int
FROM poll_vote_events WHERE poll_id = $1`, pollID).Scan(&voteEvents, &retractEvents); err != nil {
		t.Fatalf("count vote events: %v", err)
	}
	if voteEvents != 3 || retractEvents != 1 {
		t.Fatalf("vote events = %d vote/%d retract, want 3/1", voteEvents, retractEvents)
	}
}

func TestStoryStatsPostgresEventTimeSharesEmotion(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	suffix := randomSuffix(t)
	users := NewUserStore(pool)
	owner, err := users.Create(ctx, domain.User{AccessHash: 99401, Phone: "+1888" + suffix + "41", FirstName: "StoryOwner"})
	if err != nil {
		t.Fatalf("create story owner: %v", err)
	}
	viewer, err := users.Create(ctx, domain.User{AccessHash: 99402, Phone: "+1888" + suffix + "42", FirstName: "StoryViewer"})
	if err != nil {
		t.Fatalf("create story viewer: %v", err)
	}
	reposter, err := users.Create(ctx, domain.User{AccessHash: 99403, Phone: "+1888" + suffix + "43", FirstName: "StoryReposter"})
	if err != nil {
		t.Fatalf("create story reposter: %v", err)
	}
	userIDs := []int64{owner.ID, viewer.ID, reposter.ID}
	channels := NewChannelStore(pool)
	channelIDs := make([]int64, 0, 1)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM story_views WHERE owner_peer_type = 'user' AND owner_peer_id = ANY($1::bigint[]) OR owner_peer_type = 'channel' AND owner_peer_id = ANY($2::bigint[])`, userIDs, channelIDs)
		_, _ = pool.Exec(ctx, `DELETE FROM stories WHERE owner_peer_type = 'user' AND owner_peer_id = ANY($1::bigint[]) OR owner_peer_type = 'channel' AND owner_peer_id = ANY($2::bigint[])`, userIDs, channelIDs)
		_, _ = pool.Exec(ctx, `DELETE FROM channels WHERE id = ANY($1::bigint[])`, channelIDs)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = ANY($1::bigint[])`, userIDs)
	})
	period := domain.StatsPeriod{MinDate: 1_700_006_400, MaxDate: 1_700_611_200}
	stories := NewStoryStore(pool)
	ownerPeer := domain.Peer{Type: domain.PeerTypeUser, ID: owner.ID}
	created, err := stories.CreateStory(ctx, domain.StoryCreateRequest{
		Owner: ownerPeer, RandomID: 601, Date: period.MinDate, Period: 7 * 86400, Public: true,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto},
	})
	if err != nil {
		t.Fatalf("create story: %v", err)
	}
	if _, err := stories.IncrementViews(ctx, viewer.ID, ownerPeer, []int{created.Story.ID}, period.MinDate+100); err != nil {
		t.Fatalf("view story: %v", err)
	}
	if _, err := stories.SetReaction(ctx, viewer.ID, ownerPeer, created.Story.ID,
		&domain.MessageReaction{Type: domain.MessageReactionEmoji, Emoticon: "👎"}, period.MinDate+86400+100); err != nil {
		t.Fatalf("react story: %v", err)
	}
	if _, err := stories.CreateStory(ctx, domain.StoryCreateRequest{
		Owner: domain.Peer{Type: domain.PeerTypeUser, ID: reposter.ID}, RandomID: 602, Date: period.MinDate + 2*86400,
		Period: 7 * 86400, Public: true, Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto},
		Forward: &domain.StoryForward{Source: ownerPeer, From: ownerPeer, StoryID: created.Story.ID},
	}); err != nil {
		t.Fatalf("create public repost: %v", err)
	}
	channelCreated, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "PG story stats dest " + suffix, Broadcast: true, Date: period.MinDate + 40,
	})
	if err != nil {
		t.Fatalf("create public channel: %v", err)
	}
	channelIDs = append(channelIDs, channelCreated.Channel.ID)
	destination, err := channels.UpdateUsername(ctx, domain.UpdateChannelUsernameRequest{
		UserID: owner.ID, ChannelID: channelCreated.Channel.ID, Username: "pgst" + suffix,
	})
	if err != nil {
		t.Fatalf("make story destination public: %v", err)
	}
	if _, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner.ID, ChannelID: destination.ID, RandomID: 603, Message: "story share", Date: period.MinDate + 3*86400,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindStory, Story: &domain.MessageStory{
			Peer: ownerPeer, ID: created.Story.ID,
		}},
	}); err != nil {
		t.Fatalf("send story message forward: %v", err)
	}
	stats, err := stories.GetStoryStats(ctx, domain.StoryStatsRequest{
		ViewerUserID: owner.ID, Owner: ownerPeer, StoryID: created.Story.ID, Period: period,
	})
	if err != nil {
		t.Fatalf("get story stats: %v", err)
	}
	dayMap := make(map[int]domain.ChannelStatsDay, len(stats.Days))
	for _, day := range stats.Days {
		dayMap[day.Date] = day
	}
	if dayMap[pgStatsDay(period.MinDate+100)].Views != 1 {
		t.Fatalf("story view day = %+v", dayMap[pgStatsDay(period.MinDate+100)])
	}
	reactionDay := dayMap[pgStatsDay(period.MinDate+86400+100)]
	if reactionDay.Views != 0 || reactionDay.Reactions != 1 || len(reactionDay.ByReaction) != 1 {
		t.Fatalf("story reaction day = %+v, want reaction only after earlier view", reactionDay)
	}
	if got := dayMap[pgStatsDay(period.MinDate+100)].Reactions; got != 0 {
		t.Fatalf("story view day reactions = %d, want 0", got)
	}
	if dayMap[pgStatsDay(period.MinDate+2*86400)].Shares != 1 ||
		dayMap[pgStatsDay(period.MinDate+3*86400)].Shares != 1 {
		t.Fatalf("story share days = %+v", stats.Days)
	}
}
