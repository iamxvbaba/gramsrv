package memory

import (
	"context"
	"errors"
	"testing"

	"telesrv/internal/domain"
)

func TestChannelStatsMemoryEventDatesHalfOpenAndPreviousRange(t *testing.T) {
	ctx := context.Background()
	store := NewChannelStore()
	const owner, viewer int64 = 1, 2
	period := domain.StatsPeriod{MinDate: 1_700_006_400, MaxDate: 1_700_006_400 + 7*86400}
	created, err := store.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner, Title: "event dates", Broadcast: true,
		MemberUserIDs: []int64{viewer}, Date: period.MinDate - 100,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channel := created.Channel
	msgPrev, err := store.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner, ChannelID: channel.ID, RandomID: 1, Message: "prev", Date: period.MinDate - 1,
	})
	if err != nil {
		t.Fatalf("send prev: %v", err)
	}
	msgCurrent, err := store.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner, ChannelID: channel.ID, RandomID: 2, Message: "current", Date: period.MinDate,
	})
	if err != nil {
		t.Fatalf("send current: %v", err)
	}
	if _, err := store.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner, ChannelID: channel.ID, RandomID: 3, Message: "max edge", Date: period.MaxDate - 1,
	}); err != nil {
		t.Fatalf("send max edge: %v", err)
	}
	if _, err := store.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner, ChannelID: channel.ID, RandomID: 4, Message: "outside", Date: period.MaxDate,
	}); err != nil {
		t.Fatalf("send outside: %v", err)
	}
	_ = msgPrev
	reactionDay := period.MinDate + 2*86400 + 100
	if _, err := store.SetChannelMessageReactions(ctx, domain.SetChannelMessageReactionsRequest{
		UserID: viewer, ChannelID: channel.ID, MessageID: msgCurrent.Message.ID,
		Reactions: []domain.MessageReaction{{Type: domain.MessageReactionEmoji, Emoticon: "👍"}}, Date: reactionDay,
	}); err != nil {
		t.Fatalf("react: %v", err)
	}
	destCreated, err := store.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner, Title: "public dest", Broadcast: true, Date: period.MinDate,
	})
	if err != nil {
		t.Fatalf("create dest: %v", err)
	}
	dest, err := store.UpdateUsername(ctx, domain.UpdateChannelUsernameRequest{
		UserID: owner, ChannelID: destCreated.Channel.ID, Username: "memory_stage_a_forward",
	})
	if err != nil {
		t.Fatalf("make dest public: %v", err)
	}
	shareDay := period.MinDate + 3*86400 + 100
	if _, err := store.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner, ChannelID: dest.ID, RandomID: 5, Message: "forward", Date: shareDay,
		Forward: &domain.MessageForward{
			From: domain.Peer{Type: domain.PeerTypeChannel, ID: channel.ID}, Date: msgCurrent.Message.Date, ChannelPost: msgCurrent.Message.ID,
		},
	}); err != nil {
		t.Fatalf("send forward: %v", err)
	}
	stats, err := store.GetChannelStats(ctx, domain.ChannelStatsRequest{
		ViewerUserID: owner, ChannelID: channel.ID, Period: period,
	})
	if err != nil {
		t.Fatalf("get stats: %v", err)
	}
	if stats.Messages.Current != 2 || stats.Messages.Previous != 1 {
		t.Fatalf("messages current/previous = %+v, want half-open 2/1", stats.Messages)
	}
	if stats.ReactionsPerPost.Current != 0.5 || stats.SharesPerPost.Current != 0.5 {
		t.Fatalf("reactions/shares per post = %+v / %+v", stats.ReactionsPerPost, stats.SharesPerPost)
	}
	days := newMemoryStatsDayLookup(stats.Days)
	if got := days[memoryStatsDay(reactionDay)].Reactions; got != 1 {
		t.Fatalf("reaction event day reactions = %d, want 1", got)
	}
	if got := days[memoryStatsDay(msgCurrent.Message.Date)].Reactions; got != 0 {
		t.Fatalf("post day reactions = %d, want 0", got)
	}
	if got := days[memoryStatsDay(shareDay)].Shares; got != 1 {
		t.Fatalf("share event day shares = %d, want 1", got)
	}
	if got := days[memoryStatsDay(msgCurrent.Message.Date)].Shares; got != 0 {
		t.Fatalf("post day shares = %d, want 0", got)
	}
}

func newMemoryStatsDayLookup(days []domain.ChannelStatsDay) map[int]domain.ChannelStatsDay {
	out := make(map[int]domain.ChannelStatsDay, len(days))
	for _, day := range days {
		out[day.Date] = day
	}
	return out
}

func TestChannelStatsMemoryLanguagesAggregateActiveMembers(t *testing.T) {
	ctx := context.Background()
	period := domain.StatsPeriod{MinDate: 1_700_006_400, MaxDate: 1_700_006_400 + 7*86400}
	users := NewUserStore()
	ownerUser, err := users.Create(ctx, domain.User{AccessHash: 301, Phone: "15550000301", FirstName: "LangOwner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	memberUser, err := users.Create(ctx, domain.User{AccessHash: 302, Phone: "15550000302", FirstName: "LangMember"})
	if err != nil {
		t.Fatalf("create member: %v", err)
	}
	unknownUser, err := users.Create(ctx, domain.User{AccessHash: 303, Phone: "15550000303", FirstName: "LangUnknown"})
	if err != nil {
		t.Fatalf("create unknown member: %v", err)
	}
	owner, member, unknownMember := ownerUser.ID, memberUser.ID, unknownUser.ID
	channels := NewChannelStore()
	channels.AttachUserStore(users)
	if err := users.UpdateUserLanguage(ctx, owner, "EN-us"); err != nil {
		t.Fatalf("update owner language: %v", err)
	}
	if err := users.UpdateUserLanguage(ctx, member, "ru_RU"); err != nil {
		t.Fatalf("update member language: %v", err)
	}
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner, Title: "language stats", Broadcast: true,
		MemberUserIDs: []int64{member}, Date: period.MinDate - 100,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	if _, err := channels.InviteToChannel(ctx, created.Channel.ID, owner, []int64{unknownMember}, period.MinDate+100); err != nil {
		t.Fatalf("invite unknown-language member: %v", err)
	}
	stats, err := channels.GetChannelStats(ctx, domain.ChannelStatsRequest{
		ViewerUserID: owner, ChannelID: created.Channel.ID, Period: period,
	})
	if err != nil {
		t.Fatalf("get stats: %v", err)
	}
	want := []domain.ChannelStatsLanguageCount{
		{Language: "en", Count: 1},
		{Language: "ru", Count: 1},
		{Language: domain.UnknownStatsLanguage, Count: 1},
	}
	if len(stats.Languages) != len(want) {
		t.Fatalf("languages = %+v, want %+v", stats.Languages, want)
	}
	for i := range want {
		if stats.Languages[i] != want[i] {
			t.Fatalf("languages[%d] = %+v, want %+v (all=%+v)", i, stats.Languages[i], want[i], stats.Languages)
		}
	}

	// Without an attached user store every active member is honestly unknown.
	unwired := NewChannelStore()
	createdUnwired, err := unwired.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner, Title: "language stats unwired", Broadcast: true,
		MemberUserIDs: []int64{member}, Date: period.MinDate - 100,
	})
	if err != nil {
		t.Fatalf("create unwired channel: %v", err)
	}
	stats, err = unwired.GetChannelStats(ctx, domain.ChannelStatsRequest{
		ViewerUserID: owner, ChannelID: createdUnwired.Channel.ID, Period: period,
	})
	if err != nil {
		t.Fatalf("get unwired stats: %v", err)
	}
	if len(stats.Languages) != 1 || stats.Languages[0].Language != domain.UnknownStatsLanguage || stats.Languages[0].Count != 2 {
		t.Fatalf("unwired languages = %+v, want 2 unknown", stats.Languages)
	}
}

func TestChannelStatsMemoryJoinSources(t *testing.T) {
	ctx := context.Background()
	const owner int64 = 50
	period := domain.StatsPeriod{MinDate: 1_700_006_400, MaxDate: 1_700_006_400 + 7*86400}
	channels := NewChannelStore()
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner, Title: "join sources", Megagroup: true, Date: period.MinDate - 100,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelID := created.Channel.ID
	if _, err := channels.UpdateUsername(ctx, domain.UpdateChannelUsernameRequest{
		UserID: owner, ChannelID: channelID, Username: "memory_join_sources",
	}); err != nil {
		t.Fatalf("make channel public: %v", err)
	}
	adminDay := period.MinDate + 100
	if _, err := channels.InviteToChannel(ctx, channelID, owner, []int64{51}, adminDay); err != nil {
		t.Fatalf("admin add: %v", err)
	}
	searchDay := period.MinDate + 86400 + 100
	if _, err := channels.JoinChannel(ctx, channelID, 52, searchDay); err != nil {
		t.Fatalf("public search join: %v", err)
	}
	invite, err := channels.ExportInvite(ctx, domain.ExportChannelInviteRequest{
		UserID: owner, ChannelID: channelID, Date: period.MinDate + 2*86400 + 50,
	})
	if err != nil {
		t.Fatalf("export invite: %v", err)
	}
	inviteDay := period.MinDate + 2*86400 + 100
	if _, err := channels.ImportInvite(ctx, domain.ImportChannelInviteRequest{
		UserID: 53, Hash: invite.Invite.Hash, Date: inviteDay,
	}); err != nil {
		t.Fatalf("invite link join: %v", err)
	}
	if _, err := channels.SetJoinRequest(ctx, owner, channelID, true); err != nil {
		t.Fatalf("enable join request: %v", err)
	}
	if _, err := channels.JoinChannel(ctx, channelID, 54, period.MinDate+3*86400+50); !errors.Is(err, domain.ErrInviteRequestSent) {
		t.Fatalf("join request err = %v, want ErrInviteRequestSent", err)
	}
	requestDay := period.MinDate + 3*86400 + 100
	if _, err := channels.HideChatJoinRequest(ctx, domain.HideChannelJoinRequestRequest{
		UserID: owner, ChannelID: channelID, TargetUserID: 54, Approved: true, Date: requestDay,
	}); err != nil {
		t.Fatalf("approve join request: %v", err)
	}
	stats, err := channels.GetChannelStats(ctx, domain.ChannelStatsRequest{
		ViewerUserID: owner, ChannelID: channelID, Period: period,
	})
	if err != nil {
		t.Fatalf("get stats: %v", err)
	}
	days := newMemoryStatsDayLookup(stats.Days)
	want := map[int]domain.ChannelStatsSourceCount{
		memoryStatsDay(adminDay):   {Source: domain.ChannelMemberSourceAdminAdd, Count: 1},
		memoryStatsDay(searchDay):  {Source: domain.ChannelMemberSourceSearch, Count: 1},
		memoryStatsDay(inviteDay):  {Source: domain.ChannelMemberSourceInviteLink, Count: 1},
		memoryStatsDay(requestDay): {Source: domain.ChannelMemberSourceJoinRequest, Count: 1},
	}
	for day, expected := range want {
		got := days[day].NewSources
		if len(got) != 1 || got[0] != expected {
			t.Fatalf("day %d new sources = %+v, want [%+v]", day, got, expected)
		}
	}
	if len(stats.TopInviters) != 1 || stats.TopInviters[0].UserID != owner || stats.TopInviters[0].Invitations != 3 {
		t.Fatalf("top inviters = %+v, want owner with 3 attributed joins (admin add, invite link, join request)", stats.TopInviters)
	}
}

func TestChannelStatsMemoryMembershipExitAndRejoinLedger(t *testing.T) {
	ctx := context.Background()
	const owner, member, added, promoted int64 = 60, 61, 62, 63
	period := domain.StatsPeriod{MinDate: 1_700_006_400, MaxDate: 1_700_006_400 + 7*86400}
	channels := NewChannelStore()
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner, Title: "membership ledger", Megagroup: true,
		MemberUserIDs: []int64{member}, Date: period.MinDate - 100,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelID := created.Channel.ID
	addedDay := period.MinDate + 86400 + 100
	if _, err := channels.InviteToChannel(ctx, channelID, owner, []int64{added}, addedDay); err != nil {
		t.Fatalf("admin add: %v", err)
	}
	leaveDay := period.MinDate + 2*86400 + 100
	if _, err := channels.LeaveChannel(ctx, channelID, member, leaveDay); err != nil {
		t.Fatalf("leave: %v", err)
	}
	rejoinDay := period.MinDate + 3*86400 + 100
	if _, err := channels.JoinChannel(ctx, channelID, member, rejoinDay); err != nil {
		t.Fatalf("rejoin: %v", err)
	}
	kickDay := period.MinDate + 4*86400 + 100
	if _, err := channels.EditChannelBanned(ctx, domain.EditChannelBannedRequest{
		UserID: owner, ChannelID: channelID,
		Participant:  domain.Peer{Type: domain.PeerTypeUser, ID: added},
		BannedRights: domain.ChannelBannedRights{ViewMessages: true, UntilDate: period.MaxDate + 3600},
		Date:         kickDay,
	}); err != nil {
		t.Fatalf("kick: %v", err)
	}
	promoteDay := period.MinDate + 5*86400 + 100
	if _, err := channels.EditChannelAdmin(ctx, domain.EditChannelAdminRequest{
		UserID: owner, ChannelID: channelID, MemberID: promoted,
		AdminRights: domain.ChannelAdminRights{PostMessages: true}, Date: promoteDay,
	}); err != nil {
		t.Fatalf("promote non-member: %v", err)
	}
	finalLeaveDay := period.MinDate + 6*86400 + 100
	if _, err := channels.LeaveChannel(ctx, channelID, member, finalLeaveDay); err != nil {
		t.Fatalf("final leave: %v", err)
	}
	stats, err := channels.GetChannelStats(ctx, domain.ChannelStatsRequest{
		ViewerUserID: owner, ChannelID: channelID, Period: period,
	})
	if err != nil {
		t.Fatalf("get stats: %v", err)
	}
	if stats.Members.Previous != 2 || stats.Members.Current != 2 {
		t.Fatalf("members previous/current = %+v, want 2/2", stats.Members)
	}
	days := newMemoryStatsDayLookup(stats.Days)
	type wantDay struct {
		members int
		new     int
		source  domain.ChannelMemberSource
	}
	want := map[int]wantDay{
		memoryStatsDay(period.MinDate): {members: 2, new: 0},
		memoryStatsDay(addedDay):       {members: 3, new: 1, source: domain.ChannelMemberSourceAdminAdd},
		memoryStatsDay(leaveDay):       {members: 2, new: 0},
		memoryStatsDay(rejoinDay):      {members: 3, new: 1, source: domain.ChannelMemberSourceSearch},
		memoryStatsDay(kickDay):        {members: 2, new: 0},
		memoryStatsDay(promoteDay):     {members: 3, new: 1, source: domain.ChannelMemberSourceAdminAdd},
		memoryStatsDay(finalLeaveDay):  {members: 2, new: 0},
	}
	for day, expected := range want {
		got := days[day]
		if got.Members != expected.members || got.NewMembers != expected.new {
			t.Fatalf("day %d members/new = %d/%d, want %d/%d", day, got.Members, got.NewMembers, expected.members, expected.new)
		}
		if expected.source != "" {
			if len(got.NewSources) != 1 || got.NewSources[0].Source != expected.source || got.NewSources[0].Count != 1 {
				t.Fatalf("day %d sources = %+v, want [%+v]", day, got.NewSources, expected.source)
			}
		}
	}
	exitCounts := map[domain.ChannelMemberEventType]int{}
	for _, event := range channels.memberEvents[channelID] {
		if event.Type.IsExit() {
			exitCounts[event.Type]++
		}
	}
	if exitCounts[domain.ChannelMemberEventLeave] != 2 || exitCounts[domain.ChannelMemberEventKick] != 1 {
		t.Fatalf("exit event counts = %+v, want 2 leave and 1 kick", exitCounts)
	}
}

func TestChannelStatsMemoryViewSourceAttribution(t *testing.T) {
	ctx := context.Background()
	const owner, viewerA, viewerB, viewerC int64 = 80, 81, 82, 83
	period := domain.StatsPeriod{MinDate: 1_700_006_400, MaxDate: 1_700_006_400 + 7*86400}
	channels := NewChannelStore()
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner, Title: "view sources", Broadcast: true,
		MemberUserIDs: []int64{viewerA, viewerB, viewerC}, Date: period.MinDate - 100,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelID := created.Channel.ID
	post, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner, ChannelID: channelID, RandomID: 1, Message: "view me", Date: period.MinDate + 50,
	})
	if err != nil {
		t.Fatalf("send post: %v", err)
	}
	recordView := func(userID int64, date int, source domain.ChannelMessageViewSource) {
		t.Helper()
		if _, err := channels.GetChannelMessageViews(ctx, domain.ChannelMessageViewsRequest{
			UserID: userID, ChannelID: channelID, IDs: []int{post.Message.ID}, Increment: true, Date: date, Source: source,
		}); err != nil {
			t.Fatalf("record %s view: %v", source, err)
		}
	}
	day0 := period.MinDate + 100
	day1 := period.MinDate + 86400 + 100
	recordView(viewerA, day0, domain.ChannelMessageViewSourceChannelHistory)
	recordView(viewerB, day0, domain.ChannelMessageViewSourceSearch)
	recordView(viewerC, day1, domain.ChannelMessageViewSourceUnknown)
	recordView(viewerA, day1, domain.ChannelMessageViewSourceForward) // duplicate first view must not rewrite source/date
	stats, err := channels.GetChannelStats(ctx, domain.ChannelStatsRequest{
		ViewerUserID: owner, ChannelID: channelID, Period: period,
	})
	if err != nil {
		t.Fatalf("get stats: %v", err)
	}
	days := newMemoryStatsDayLookup(stats.Days)
	if got := days[memoryStatsDay(day0)]; got.Views != 2 || len(got.ViewSources) != 2 ||
		got.ViewSources[0] != (domain.ChannelStatsViewSourceCount{Source: domain.ChannelMessageViewSourceChannelHistory, Count: 1}) ||
		got.ViewSources[1] != (domain.ChannelStatsViewSourceCount{Source: domain.ChannelMessageViewSourceSearch, Count: 1}) {
		t.Fatalf("day0 view sources = %+v", got.ViewSources)
	}
	if got := days[memoryStatsDay(day1)]; got.Views != 1 || len(got.ViewSources) != 1 ||
		got.ViewSources[0] != (domain.ChannelStatsViewSourceCount{Source: domain.ChannelMessageViewSourceUnknown, Count: 1}) {
		t.Fatalf("day1 view sources = %+v", got.ViewSources)
	}
}

func TestChannelStatsMemoryMuteHistoryReplay(t *testing.T) {
	ctx := context.Background()
	const owner, memberA, memberB int64 = 70, 71, 72
	period := domain.StatsPeriod{MinDate: 1_700_006_400, MaxDate: 1_700_006_400 + 7*86400}
	channels := NewChannelStore()
	passwords := NewPasswordStore()
	channels.AttachNotifySettingsStore(passwords)
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner, Title: "mute history", Broadcast: true,
		MemberUserIDs: []int64{memberA, memberB}, Date: period.MinDate - 100,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelID := created.Channel.ID
	peer := domain.Peer{Type: domain.PeerTypeChannel, ID: channelID}
	category := domain.NotifyScope{Kind: domain.NotifyScopeBroadcasts}
	untilDay3 := period.MinDate + 3*86400
	untilAfterPeriod := period.MaxDate + 3600
	zero := 0
	if err := passwords.SaveNotifySettingsAt(ctx, memberA, category, domain.PeerNotifySettings{MuteUntil: &untilDay3}, period.MinDate+86400+100); err != nil {
		t.Fatalf("mute memberA: %v", err)
	}
	if err := passwords.SaveNotifySettingsAt(ctx, memberB, category, domain.PeerNotifySettings{MuteUntil: &untilAfterPeriod}, period.MinDate+86400+100); err != nil {
		t.Fatalf("mute memberB: %v", err)
	}
	if err := passwords.SaveNotifySettingsAt(ctx, memberB, domain.NotifyScope{Kind: domain.NotifyScopePeer, Peer: peer}, domain.PeerNotifySettings{MuteUntil: &zero}, period.MinDate+4*86400+100); err != nil {
		t.Fatalf("unmute memberB peer: %v", err)
	}
	if err := passwords.SaveNotifySettingsAt(ctx, memberA, category, domain.PeerNotifySettings{MuteUntil: &untilAfterPeriod}, period.MinDate+5*86400+100); err != nil {
		t.Fatalf("re-mute memberA: %v", err)
	}
	if err := passwords.ResetNotifySettingsAt(ctx, memberA, period.MinDate+6*86400+100); err != nil {
		t.Fatalf("reset memberA: %v", err)
	}
	// A post-period setting changes current state but must not rewrite the
	// historical period-end EnabledNotifications snapshot.
	if err := passwords.SaveNotifySettingsAt(ctx, memberA, category, domain.PeerNotifySettings{MuteUntil: &untilAfterPeriod}, period.MaxDate+100); err != nil {
		t.Fatalf("post-period mute memberA: %v", err)
	}
	stats, err := channels.GetChannelStats(ctx, domain.ChannelStatsRequest{
		ViewerUserID: owner, ChannelID: channelID, Period: period,
	})
	if err != nil {
		t.Fatalf("get stats: %v", err)
	}
	if !stats.MuteHistoryComplete {
		t.Fatal("memory mute history must be complete")
	}
	if stats.EnabledNotifications.Part != 3 || stats.EnabledNotifications.Total != 3 {
		t.Fatalf("enabled notifications = %+v, want historical period-end 3/3", stats.EnabledNotifications)
	}
	days := newMemoryStatsDayLookup(stats.Days)
	want := []int{0, 2, 2, 1, 0, 1, 0}
	for i, expected := range want {
		day := memoryStatsDay(period.MinDate + i*86400)
		if got := days[day].MutedMembers; got != expected {
			t.Fatalf("day %d muted members = %d, want %d", i, got, expected)
		}
	}
}

func TestChannelStatsMemorySeparatesStoryViewAndReactionDates(t *testing.T) {
	ctx := context.Background()
	const owner, member int64 = 40, 41
	period := domain.StatsPeriod{MinDate: 1_700_006_400, MaxDate: 1_700_006_400 + 7*86400}
	channels := NewChannelStore()
	stories := NewStoryStore(channels)
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner, Title: "story reaction dates", Broadcast: true,
		MemberUserIDs: []int64{member}, Date: period.MinDate - 100,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	peer := domain.Peer{Type: domain.PeerTypeChannel, ID: created.Channel.ID}
	story, err := stories.CreateStory(ctx, domain.StoryCreateRequest{
		Owner: peer, RandomID: 1, Date: period.MinDate, Period: 7 * 86400, Public: true,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto},
	})
	if err != nil {
		t.Fatalf("create story: %v", err)
	}
	viewDate := period.MinDate + 100
	reactionDate := period.MinDate + 86400 + 100
	if _, err := stories.IncrementViews(ctx, member, peer, []int{story.Story.ID}, viewDate); err != nil {
		t.Fatalf("view story: %v", err)
	}
	if _, err := stories.SetReaction(ctx, member, peer, story.Story.ID,
		&domain.MessageReaction{Type: domain.MessageReactionEmoji, Emoticon: "dY`?"}, reactionDate); err != nil {
		t.Fatalf("react story: %v", err)
	}
	stats, err := channels.GetChannelStats(ctx, domain.ChannelStatsRequest{
		ViewerUserID: owner, ChannelID: created.Channel.ID, Period: period,
	})
	if err != nil {
		t.Fatalf("get channel stats: %v", err)
	}
	days := newMemoryStatsDayLookup(stats.Days)
	viewDay := days[memoryStatsDay(viewDate)]
	if viewDay.StoryViews != 1 || viewDay.StoryReactions != 0 {
		t.Fatalf("story view day = %+v, want one view and no reaction", viewDay)
	}
	reactionDay := days[memoryStatsDay(reactionDate)]
	if reactionDay.StoryViews != 0 || reactionDay.StoryReactions != 1 || len(reactionDay.StoryByReaction) != 1 {
		t.Fatalf("story reaction day = %+v, want reaction only after earlier view", reactionDay)
	}
}

func TestChannelStatsMemoryNotifyStoriesAdminAndHours(t *testing.T) {
	ctx := context.Background()
	const owner, member, invitee int64 = 10, 11, 12
	period := domain.StatsPeriod{MinDate: 1_700_006_400, MaxDate: 1_700_006_400 + 7*86400}
	channels := NewChannelStore()
	passwords := NewPasswordStore()
	channels.AttachNotifySettingsStore(passwords)
	stories := NewStoryStore(channels)
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner, Title: "memory enrich", Megagroup: true,
		MemberUserIDs: []int64{member}, Date: period.MinDate - 100,
	})
	if err != nil {
		t.Fatalf("create megagroup: %v", err)
	}
	group := created.Channel
	peer := domain.Peer{Type: domain.PeerTypeChannel, ID: group.ID}
	muteUntil := period.MaxDate + 3600
	if err := passwords.SaveNotifySettingsAt(ctx, member, domain.NotifyScope{Kind: domain.NotifyScopeChats}, domain.PeerNotifySettings{MuteUntil: &muteUntil}, period.MinDate+100); err != nil {
		t.Fatalf("save category mute: %v", err)
	}
	msg, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner, ChannelID: group.ID, RandomID: 1, Message: "text", Date: period.MinDate + 3600,
	})
	if err != nil {
		t.Fatalf("send text: %v", err)
	}
	if _, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner, ChannelID: group.ID, RandomID: 2, Message: "photo", Date: period.MinDate + 86400 + 2*3600,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto},
	}); err != nil {
		t.Fatalf("send photo: %v", err)
	}
	if _, err := channels.InviteToChannel(ctx, group.ID, owner, []int64{invitee}, period.MinDate+86400+3*3600); err != nil {
		t.Fatalf("invite: %v", err)
	}
	if _, err := channels.EditChannelMessage(ctx, domain.EditChannelMessageRequest{
		UserID: owner, ChannelID: group.ID, ID: msg.Message.ID, Message: "edited", EditDate: period.MinDate + 2*86400,
	}); err != nil {
		t.Fatalf("edit: %v", err)
	}
	if _, err := channels.DeleteChannelMessages(ctx, domain.DeleteChannelMessagesRequest{
		UserID: owner, ChannelID: group.ID, IDs: []int{msg.Message.ID}, Date: period.MinDate + 90100,
	}); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := stories.CreateStory(ctx, domain.StoryCreateRequest{
		Owner: peer, RandomID: 1, Date: period.MinDate + 3*86400, Period: 7 * 86400,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto},
	}); err != nil {
		t.Fatalf("create channel story: %v", err)
	}
	stats, err := channels.GetChannelStats(ctx, domain.ChannelStatsRequest{
		ViewerUserID: owner, ChannelID: group.ID, Period: period,
	})
	if err != nil {
		t.Fatalf("get stats: %v", err)
	}
	total := stats.EnabledNotifications.Total
	if total != 3 || stats.EnabledNotifications.Part != 2 {
		t.Fatalf("enabled notifications = %+v, want owner enabled and member muted (2/3)", stats.EnabledNotifications)
	}
	if stats.TopHours[2] != 1 {
		t.Fatalf("top hours = %v, want the surviving photo at hour 2", stats.TopHours)
	}
	if len(stats.TopAdmins) == 0 || stats.TopAdmins[0].UserID != owner || stats.TopAdmins[0].Deleted != 1 {
		t.Fatalf("top admins = %+v", stats.TopAdmins)
	}
	if len(stats.TopInviters) == 0 || stats.TopInviters[0].UserID != owner || stats.TopInviters[0].Invitations != 1 {
		t.Fatalf("top inviters = %+v", stats.TopInviters)
	}
	if len(stats.RecentStories) != 1 || stats.RecentStories[0].StoryID != 1 {
		t.Fatalf("recent stories = %+v", stats.RecentStories)
	}
	dayIndex := newMemoryStatsDayLookup(stats.Days)
	if got := dayIndex[memoryStatsDay(period.MinDate+86400+3600)].ActionsEdited; got != 0 {
		t.Fatalf("edit action on wrong day = %d", got)
	}
	if got := dayIndex[memoryStatsDay(period.MinDate+2*86400)].ActionsEdited; got != 1 {
		t.Fatalf("edited action day = %d, want 1", got)
	}
	if got := dayIndex[memoryStatsDay(period.MinDate+90100)].ActionsDeleted; got != 1 {
		t.Fatalf("deleted action day = %d, want 1", got)
	}
}

func TestPollStatsMemoryVoteEventHistory(t *testing.T) {
	ctx := context.Background()
	store := NewPollStore()
	const pollID int64 = 9
	if err := store.CreatePoll(ctx, domain.PollDefinition{
		ID: pollID, CreatorUserID: 1, Options: [][]byte{[]byte("a"), []byte("b")},
	}); err != nil {
		t.Fatalf("create poll: %v", err)
	}
	period := domain.StatsPeriod{MinDate: 1_700_006_400, MaxDate: 1_700_006_400 + 7*86400}
	if err := store.Vote(pollID, 2, [][]byte{[]byte("a")}, period.MinDate+100); err != nil {
		t.Fatalf("vote u2: %v", err)
	}
	if err := store.Vote(pollID, 3, [][]byte{[]byte("a")}, period.MinDate+86400+100); err != nil {
		t.Fatalf("vote u3: %v", err)
	}
	if err := store.Vote(pollID, 2, [][]byte{[]byte("b")}, period.MinDate+2*86400+100); err != nil {
		t.Fatalf("re-vote u2: %v", err)
	}
	if err := store.Vote(pollID, 3, nil, period.MinDate+3*86400+100); err != nil {
		t.Fatalf("retract u3: %v", err)
	}
	stats, err := store.GetPollStats(ctx, domain.PollStatsRequest{PollID: pollID, Period: period})
	if err != nil {
		t.Fatalf("get poll stats: %v", err)
	}
	days := newMemoryStatsDayLookup(stats.Days)
	if got := days[memoryStatsDay(period.MinDate+100)].Votes; got != 1 {
		t.Fatalf("original vote day votes = %d, want 1 from durable event history", got)
	}
	if got := days[memoryStatsDay(period.MinDate+86400+100)].Votes; got != 1 {
		t.Fatalf("vote day votes = %d, want 1", got)
	}
	if got := days[memoryStatsDay(period.MinDate+2*86400+100)].Votes; got != 1 {
		t.Fatalf("re-vote day votes = %d, want 1", got)
	}
	if got := days[memoryStatsDay(period.MinDate+3*86400+100)].Votes; got != 0 {
		t.Fatalf("retraction day votes = %d, want 0", got)
	}
	events := store.voteEvents[pollID]
	if len(events) != 4 || events[0].Type != domain.PollVoteEventVote ||
		events[2].Type != domain.PollVoteEventVote || events[3].Type != domain.PollVoteEventRetract {
		t.Fatalf("vote events = %+v, want vote/vote/vote/retract", events)
	}
}

func TestStoryStatsMemoryEventTimeSharesAndEmotion(t *testing.T) {
	ctx := context.Background()
	channels := NewChannelStore()
	stories := NewStoryStore(channels)
	period := domain.StatsPeriod{MinDate: 1_700_006_400, MaxDate: 1_700_006_400 + 7*86400}
	owner := domain.Peer{Type: domain.PeerTypeUser, ID: 20}
	created, err := stories.CreateStory(ctx, domain.StoryCreateRequest{
		Owner: owner, RandomID: 1, Date: period.MinDate, Period: 7 * 86400, Public: true,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto},
	})
	if err != nil {
		t.Fatalf("create story: %v", err)
	}
	if _, err := stories.IncrementViews(ctx, 21, owner, []int{created.Story.ID}, period.MinDate+100); err != nil {
		t.Fatalf("view: %v", err)
	}
	if _, err := stories.SetReaction(ctx, 21, owner, created.Story.ID,
		&domain.MessageReaction{Type: domain.MessageReactionEmoji, Emoticon: "👎"}, period.MinDate+86400+100); err != nil {
		t.Fatalf("react: %v", err)
	}
	if _, err := stories.CreateStory(ctx, domain.StoryCreateRequest{
		Owner: domain.Peer{Type: domain.PeerTypeUser, ID: 23}, RandomID: 2, Date: period.MinDate + 2*86400,
		Period: 7 * 86400, Public: true, Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto},
		Forward: &domain.StoryForward{Source: owner, From: owner, StoryID: created.Story.ID},
	}); err != nil {
		t.Fatalf("repost: %v", err)
	}
	stats, err := stories.GetStoryStats(ctx, domain.StoryStatsRequest{
		ViewerUserID: 20, Owner: owner, StoryID: created.Story.ID, Period: period,
	})
	if err != nil {
		t.Fatalf("get story stats: %v", err)
	}
	days := newMemoryStatsDayLookup(stats.Days)
	if got := days[memoryStatsDay(period.MinDate+100)].Views; got != 1 {
		t.Fatalf("story view day views = %d, want 1", got)
	}
	reactionDay := days[memoryStatsDay(period.MinDate+86400+100)]
	if reactionDay.Views != 0 || reactionDay.Reactions != 1 {
		t.Fatalf("story reaction day = %+v, want reaction only after earlier view", reactionDay)
	}
	if got := days[memoryStatsDay(period.MinDate+100)].Reactions; got != 0 {
		t.Fatalf("story view day reactions = %d, want 0", got)
	}
	if reactionDay.ByReaction[0].Reaction.Emoticon != "👎" {
		t.Fatalf("story reaction value = %+v", reactionDay.ByReaction)
	}
	if got := days[memoryStatsDay(period.MinDate+2*86400)].Shares; got != 1 {
		t.Fatalf("story share day shares = %d, want 1", got)
	}
}
