package rpc

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap/zaptest"

	appchannels "telesrv/internal/app/channels"
	apppolls "telesrv/internal/app/polls"
	appstories "telesrv/internal/app/stories"
	appusers "telesrv/internal/app/users"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

type decodedStatsGraph struct {
	Columns    [][]any           `json:"columns"`
	Types      map[string]string `json:"types"`
	Names      map[string]string `json:"names"`
	Colors     map[string]string `json:"colors"`
	Stacked    bool              `json:"stacked"`
	Percentage bool              `json:"percentage"`
}

func decodeStatsGraph(t *testing.T, class tg.StatsGraphClass) decodedStatsGraph {
	t.Helper()
	graph, ok := class.(*tg.StatsGraph)
	if !ok {
		t.Fatalf("graph = %T, want *tg.StatsGraph", class)
	}
	var out decodedStatsGraph
	if err := json.Unmarshal([]byte(graph.JSON.Data), &out); err != nil {
		t.Fatalf("decode graph JSON: %v (%s)", err, graph.JSON.Data)
	}
	return out
}

func statsGraphColumnByLabel(t *testing.T, graph decodedStatsGraph, label string) []int {
	t.Helper()
	for key, name := range graph.Names {
		if name != label {
			continue
		}
		for _, column := range graph.Columns {
			if len(column) == 0 || column[0] != key {
				continue
			}
			values := make([]int, 0, len(column)-1)
			for _, raw := range column[1:] {
				value, ok := raw.(float64)
				if !ok {
					t.Fatalf("graph column %q has non-number %T", key, raw)
				}
				values = append(values, int(value))
			}
			return values
		}
	}
	t.Fatalf("graph has no column labelled %q (names=%v)", label, graph.Names)
	return nil
}

func sumStatsValues(values []int) int {
	total := 0
	for _, value := range values {
		total += value
	}
	return total
}

func statsGraphXValues(t *testing.T, graph decodedStatsGraph) []int64 {
	t.Helper()
	if len(graph.Columns) == 0 {
		t.Fatalf("graph has no columns")
	}
	out := make([]int64, 0, len(graph.Columns[0])-1)
	for _, raw := range graph.Columns[0][1:] {
		value, ok := raw.(float64)
		if !ok {
			t.Fatalf("x value %T is not numeric", raw)
		}
		out = append(out, int64(value)/1000)
	}
	return out
}

func requireUnavailableGraph(t *testing.T, name string, class tg.StatsGraphClass) {
	t.Helper()
	graph, ok := class.(*tg.StatsGraphError)
	if !ok {
		t.Fatalf("%s = %T, want *tg.StatsGraphError", name, class)
	}
	if graph.Error != "GRAPH_NOT_AVAILABLE" {
		t.Fatalf("%s error = %q, want GRAPH_NOT_AVAILABLE", name, graph.Error)
	}
}

func TestStatsBroadcastStageAFieldsStoryNotifyDarkAndZoom(t *testing.T) {
	ctx := context.Background()
	const now = 1_700_611_200
	periodMin := now - 7*86400
	users := memory.NewUserStore()
	owner, _ := users.Create(ctx, domain.User{AccessHash: 9101, Phone: "15550009101", FirstName: "Owner"})
	viewer, _ := users.Create(ctx, domain.User{AccessHash: 9102, Phone: "15550009102", FirstName: "Viewer"})
	muted, _ := users.Create(ctx, domain.User{AccessHash: 9103, Phone: "15550009103", FirstName: "Muted"})
	channels := memory.NewChannelStore()
	passwordStore := memory.NewPasswordStore()
	channels.AttachNotifySettingsStore(passwordStore)
	channels.AttachUserStore(users)
	if err := users.UpdateUserLanguage(ctx, owner.ID, "EN-us"); err != nil {
		t.Fatalf("set owner language: %v", err)
	}
	if err := users.UpdateUserLanguage(ctx, viewer.ID, "ru-RU"); err != nil {
		t.Fatalf("set viewer language: %v", err)
	}
	if err := users.UpdateUserLanguage(ctx, muted.ID, "ru"); err != nil {
		t.Fatalf("set muted language: %v", err)
	}
	storyStore := memory.NewStoryStore(channels)
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "stage-a broadcast", Broadcast: true,
		MemberUserIDs: []int64{viewer.ID, muted.ID}, Date: periodMin - 100,
	})
	if err != nil {
		t.Fatalf("create broadcast: %v", err)
	}
	source := created.Channel
	t0 := periodMin + 3600
	t1 := periodMin + 86400 + 3600
	t2 := periodMin + 2*86400 + 2*3600
	t3 := periodMin + 3*86400 + 3*3600
	t4 := periodMin + 4*86400 + 4*3600
	post, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner.ID, ChannelID: source.ID, RandomID: 1, Message: "post", Date: t0,
	})
	if err != nil {
		t.Fatalf("send post: %v", err)
	}
	if _, err := channels.GetChannelMessageViews(ctx, domain.ChannelMessageViewsRequest{
		UserID: viewer.ID, ChannelID: source.ID, IDs: []int{post.Message.ID}, Increment: true, Date: t2,
	}); err != nil {
		t.Fatalf("view post: %v", err)
	}
	if _, err := channels.SetChannelMessageReactions(ctx, domain.SetChannelMessageReactionsRequest{
		UserID: viewer.ID, ChannelID: source.ID, MessageID: post.Message.ID,
		Reactions: []domain.MessageReaction{{Type: domain.MessageReactionEmoji, Emoticon: "👍"}}, Date: t1,
	}); err != nil {
		t.Fatalf("positive reaction: %v", err)
	}
	if _, err := channels.SetChannelMessageReactions(ctx, domain.SetChannelMessageReactionsRequest{
		UserID: muted.ID, ChannelID: source.ID, MessageID: post.Message.ID,
		Reactions: []domain.MessageReaction{{Type: domain.MessageReactionEmoji, Emoticon: "👎"}}, Date: t1,
	}); err != nil {
		t.Fatalf("negative reaction: %v", err)
	}

	channelPeer := domain.Peer{Type: domain.PeerTypeChannel, ID: source.ID}
	story, err := storyStore.CreateStory(ctx, domain.StoryCreateRequest{
		Owner: channelPeer, RandomID: 11, Date: t2, Period: 7 * 86400, Public: true,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto},
	})
	if err != nil {
		t.Fatalf("create channel story: %v", err)
	}
	if _, err := storyStore.IncrementViews(ctx, viewer.ID, channelPeer, []int{story.Story.ID}, t3); err != nil {
		t.Fatalf("view story: %v", err)
	}
	if _, err := storyStore.SetReaction(ctx, viewer.ID, channelPeer, story.Story.ID,
		&domain.MessageReaction{Type: domain.MessageReactionEmoji, Emoticon: "🔥"}, t3); err != nil {
		t.Fatalf("react story: %v", err)
	}
	if _, err := storyStore.CreateStory(ctx, domain.StoryCreateRequest{
		Owner: domain.Peer{Type: domain.PeerTypeUser, ID: viewer.ID}, RandomID: 12, Date: t4, Period: 7 * 86400,
		Public: true, Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto},
		Forward: &domain.StoryForward{Source: channelPeer, From: channelPeer, StoryID: story.Story.ID},
	}); err != nil {
		t.Fatalf("create public story repost: %v", err)
	}
	destCreated, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "public story destination", Broadcast: true, Date: t4,
	})
	if err != nil {
		t.Fatalf("create story destination: %v", err)
	}
	destination, err := channels.UpdateUsername(ctx, domain.UpdateChannelUsernameRequest{
		UserID: owner.ID, ChannelID: destCreated.Channel.ID, Username: "stage_a_story_dest",
	})
	if err != nil {
		t.Fatalf("make story destination public: %v", err)
	}
	if _, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner.ID, ChannelID: destination.ID, RandomID: 13, Message: "story share", Date: t4,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindStory, Story: &domain.MessageStory{
			Peer: channelPeer, ID: story.Story.ID,
		}},
	}); err != nil {
		t.Fatalf("send story forward: %v", err)
	}

	muteUntil := now + 3600
	zero := 0
	if err := passwordStore.SaveNotifySettingsAt(ctx, viewer.ID, domain.NotifyScope{Kind: domain.NotifyScopeBroadcasts}, domain.PeerNotifySettings{MuteUntil: &muteUntil}, periodMin+100); err != nil {
		t.Fatalf("save category mute: %v", err)
	}
	if err := passwordStore.SaveNotifySettingsAt(ctx, muted.ID, domain.NotifyScope{Kind: domain.NotifyScopeBroadcasts}, domain.PeerNotifySettings{MuteUntil: &muteUntil}, periodMin+100); err != nil {
		t.Fatalf("save category mute for muted: %v", err)
	}
	if err := passwordStore.SaveNotifySettingsAt(ctx, viewer.ID, domain.NotifyScope{Kind: domain.NotifyScopePeer, Peer: channelPeer}, domain.PeerNotifySettings{MuteUntil: &zero}, periodMin+200); err != nil {
		t.Fatalf("save peer unmute: %v", err)
	}

	statsCache := memory.NewStatsGraphCacheStore()
	router := New(Config{}, Deps{
		Users:           appusers.NewService(users),
		Channels:        appchannels.NewService(channels),
		Stories:         appstories.NewService(storyStore),
		StatsGraphCache: statsCache,
	}, zaptest.NewLogger(t), fixedClock{now: time.Unix(now, 0)})
	ctxOwner := WithUserID(ctx, owner.ID)
	inputSource := &tg.InputChannel{ChannelID: source.ID, AccessHash: source.AccessHash}
	broadcast, err := router.onStatsGetBroadcastStats(ctxOwner, &tg.StatsGetBroadcastStatsRequest{
		Channel: inputSource, Dark: true,
	})
	if err != nil {
		t.Fatalf("get broadcast stats: %v", err)
	}
	if broadcast.EnabledNotifications.Part != 2 || broadcast.EnabledNotifications.Total != 3 {
		t.Fatalf("enabled notifications = %+v, want 2/3", broadcast.EnabledNotifications)
	}
	if broadcast.ViewsPerStory.Current != 1 || broadcast.SharesPerStory.Current != 2 || broadcast.ReactionsPerStory.Current != 1 {
		t.Fatalf("story metrics = views %+v shares %+v reactions %+v", broadcast.ViewsPerStory, broadcast.SharesPerStory, broadcast.ReactionsPerStory)
	}

	interactions := decodeStatsGraph(t, broadcast.InteractionsGraph)
	if interactions.Colors["y0"] != "#5CA5F2" || interactions.Colors["y2"] != "#F6AD55" {
		t.Fatalf("dark palette colors = %+v", interactions.Colors)
	}
	if len(interactions.Columns) != 4 || interactions.Types["y2"] != "line" {
		t.Fatalf("interactions graph shape = %+v", interactions)
	}
	viewsValues := statsGraphColumnByLabel(t, interactions, "Views")
	reactionValues := statsGraphColumnByLabel(t, interactions, "Reactions")
	xValues := statsGraphXValues(t, interactions)
	for i, x := range xValues {
		switch statsDayStart(int(x)) {
		case statsDayStart(t1):
			if reactionValues[i] != 2 {
				t.Fatalf("reaction day %d = %d, want 2 (post date must not receive reactions)", x, reactionValues[i])
			}
		case statsDayStart(t0):
			if reactionValues[i] != 0 {
				t.Fatalf("post day %d reactions = %d, want 0", x, reactionValues[i])
			}
		case statsDayStart(t2):
			if viewsValues[i] != 1 {
				t.Fatalf("view event day %d views = %d, want 1", x, viewsValues[i])
			}
		}
	}

	emotions := decodeStatsGraph(t, broadcast.ReactionsByEmotionGraph)
	if !emotions.Stacked || emotions.Types["y0"] != "bar" || emotions.Names["y0"] != "Positive" ||
		emotions.Names["y1"] != "Negative" || emotions.Names["y2"] != "Other" {
		t.Fatalf("emotion graph shape = %+v", emotions)
	}
	if sumStatsValues(statsGraphColumnByLabel(t, emotions, "Positive")) != 1 ||
		sumStatsValues(statsGraphColumnByLabel(t, emotions, "Negative")) != 1 {
		t.Fatalf("emotion values = %+v", emotions)
	}
	topHours := decodeStatsGraph(t, broadcast.TopHoursGraph)
	hourValues := statsGraphColumnByLabel(t, topHours, "Views")
	if len(hourValues) != 24 || hourValues[2] != 1 {
		t.Fatalf("top hours = %v, want hour 2 view", hourValues)
	}
	storyInteractions := decodeStatsGraph(t, broadcast.StoryInteractionsGraph)
	if sumStatsValues(statsGraphColumnByLabel(t, storyInteractions, "Views")) != 1 ||
		sumStatsValues(statsGraphColumnByLabel(t, storyInteractions, "Shares")) != 2 {
		t.Fatalf("story interactions = %+v", storyInteractions)
	}
	storyEmotions := decodeStatsGraph(t, broadcast.StoryReactionsByEmotionGraph)
	if sumStatsValues(statsGraphColumnByLabel(t, storyEmotions, "Positive")) != 1 {
		t.Fatalf("story emotion graph = %+v", storyEmotions)
	}
	recentMessages, recentStories := 0, 0
	for _, item := range broadcast.RecentPostsInteractions {
		switch typed := item.(type) {
		case *tg.PostInteractionCountersMessage:
			recentMessages++
		case *tg.PostInteractionCountersStory:
			recentStories++
			if typed.StoryID != story.Story.ID || typed.Views != 1 || typed.Forwards != 2 || typed.Reactions != 1 {
				t.Fatalf("recent story counter = %+v", typed)
			}
		}
	}
	if recentMessages != 1 || recentStories != 1 {
		t.Fatalf("recent interactions messages=%d stories=%d", recentMessages, recentStories)
	}
	languages := decodeStatsGraph(t, broadcast.LanguagesGraph)
	if !languages.Percentage || languages.Types["y0"] != "area" {
		t.Fatalf("languages graph shape = %+v", languages)
	}
	if len(languages.Columns) != 2 || len(languages.Columns[0]) != 3 ||
		languages.Columns[0][1] != "ru" || languages.Columns[0][2] != "en" {
		t.Fatalf("languages x labels = %+v, want ru/en", languages.Columns)
	}
	if values := statsGraphColumnByLabel(t, languages, "Followers"); len(values) != 2 || values[0] != 2 || values[1] != 1 {
		t.Fatalf("languages follower counts = %v, want [2 1]", values)
	}
	muteGraph := decodeStatsGraph(t, broadcast.MuteGraph)
	if muteGraph.Types["y0"] != "line" || muteGraph.Names["y0"] != "Muted" {
		t.Fatalf("mute graph shape = %+v", muteGraph)
	}
	mutedValues := statsGraphColumnByLabel(t, muteGraph, "Muted")
	if len(mutedValues) != 7 || sumStatsValues(mutedValues) != 7 {
		t.Fatalf("mute graph values = %v, want seven days with one muted member each", mutedValues)
	}
	requireUnavailableGraph(t, "IvInteractionsGraph", broadcast.IvInteractionsGraph)
	viewsBySource := decodeStatsGraph(t, broadcast.ViewsBySourceGraph)
	if !viewsBySource.Stacked || viewsBySource.Types["y0"] != "bar" ||
		sumStatsValues(statsGraphColumnByLabel(t, viewsBySource, "Unknown")) != 1 {
		t.Fatalf("views-by-source graph = %+v, want one unknown-source view", viewsBySource)
	}
	followersBySource := decodeStatsGraph(t, broadcast.NewFollowersBySourceGraph)
	if !followersBySource.Stacked || followersBySource.Types["y0"] != "bar" ||
		sumStatsValues(statsGraphColumnByLabel(t, followersBySource, "Other")) != 0 {
		t.Fatalf("followers-by-source graph = %+v, want empty stacked bar", followersBySource)
	}

	// Zoom token round-trip, zoom, tamper, expiry, and ownership denial.
	graph, ok := broadcast.InteractionsGraph.(*tg.StatsGraph)
	if !ok {
		t.Fatalf("interactions graph = %T, want *tg.StatsGraph", broadcast.InteractionsGraph)
	}
	token, hasToken := graph.GetZoomToken()
	if !hasToken || token == "" {
		t.Fatalf("broadcast graph missing zoom_token")
	}
	loaded, err := router.onStatsLoadAsyncGraph(ctxOwner, &tg.StatsLoadAsyncGraphRequest{Token: token})
	if err != nil {
		t.Fatalf("load async graph: %v", err)
	}
	loadedGraph := decodeStatsGraph(t, loaded)
	if loadedGraph.Colors["y0"] != "#5CA5F2" || len(loadedGraph.Columns[0]) != len(interactions.Columns[0]) {
		t.Fatalf("round-trip graph = %+v", loadedGraph)
	}
	zoomReq := &tg.StatsLoadAsyncGraphRequest{Token: token}
	zoomReq.SetX(int64(t1) * 1000)
	zoomed, err := router.onStatsLoadAsyncGraph(ctxOwner, zoomReq)
	if err != nil {
		t.Fatalf("load zoomed graph: %v", err)
	}
	zoomedGraph := decodeStatsGraph(t, zoomed)
	if len(zoomedGraph.Columns[0]) != 2 {
		t.Fatalf("zoomed x columns = %+v, want one day", zoomedGraph.Columns[0])
	}
	badZoomReq := &tg.StatsLoadAsyncGraphRequest{Token: token}
	badZoomReq.SetX(int64(periodMin-10) * 1000)
	if got, _ := router.onStatsLoadAsyncGraph(ctxOwner, badZoomReq); func() bool {
		_, ok := got.(*tg.StatsGraphError)
		return !ok
	}() {
		t.Fatalf("out-of-range zoom = %T, want *tg.StatsGraphError", got)
	}
	if got, _ := router.onStatsLoadAsyncGraph(ctxOwner, &tg.StatsLoadAsyncGraphRequest{Token: token + "x"}); func() bool {
		_, ok := got.(*tg.StatsGraphError)
		return !ok
	}() {
		t.Fatalf("tampered token = %T, want *tg.StatsGraphError", got)
	}
	if got, _ := router.onStatsLoadAsyncGraph(WithUserID(ctx, viewer.ID), &tg.StatsLoadAsyncGraphRequest{Token: token}); func() bool {
		_, ok := got.(*tg.StatsGraphError)
		return !ok
	}() {
		t.Fatalf("foreign token = %T, want *tg.StatsGraphError", got)
	}
	claim, ok := router.parseStatsGraphToken(token, now)
	if !ok {
		t.Fatalf("parse issued token failed")
	}
	expired := router.signStatsGraphToken(claim, now-1)
	if got, _ := router.onStatsLoadAsyncGraph(ctxOwner, &tg.StatsLoadAsyncGraphRequest{Token: expired}); func() bool {
		_, ok := got.(*tg.StatsGraphError)
		return !ok
	}() {
		t.Fatalf("expired token = %T, want *tg.StatsGraphError", got)
	}
	cacheKey := statsGraphCacheKey(claim)
	if cachedData, ok, err := statsCache.GetStatsGraphCache(ctx, cacheKey, now); err != nil || !ok || cachedData == "" {
		t.Fatalf("async graph cache after load = ok:%v err:%v data:%q, want stored entry", ok, err, cachedData)
	}
	const sentinelGraph = `{"columns":[["x"]],"types":{},"names":{},"colors":{}}`
	if err := statsCache.PutStatsGraphCache(ctx, cacheKey, sentinelGraph, now+statsGraphCacheTTLSeconds); err != nil {
		t.Fatalf("seed shared graph cache: %v", err)
	}
	cached, err := router.onStatsLoadAsyncGraph(ctxOwner, &tg.StatsLoadAsyncGraphRequest{Token: token})
	if err != nil {
		t.Fatalf("load cached graph: %v", err)
	}
	cachedTyped, ok := cached.(*tg.StatsGraph)
	if !ok || cachedTyped.JSON.Data != sentinelGraph {
		t.Fatalf("load cached graph = %#v, want cached sentinel JSON", cached)
	}
	if token, ok := cachedTyped.GetZoomToken(); !ok || token == "" {
		t.Fatalf("cached graph missing fresh zoom_token")
	}
}

func TestStatsMegagroupStageAMessagesActionsAdminsInvitersHoursUsers(t *testing.T) {
	ctx := context.Background()
	const now = 1_700_611_200
	periodMin := now - 7*86400
	users := memory.NewUserStore()
	owner, _ := users.Create(ctx, domain.User{AccessHash: 9201, Phone: "15550009201", FirstName: "Owner"})
	member, _ := users.Create(ctx, domain.User{AccessHash: 9202, Phone: "15550009202", FirstName: "Member"})
	invitee, _ := users.Create(ctx, domain.User{AccessHash: 9203, Phone: "15550009203", FirstName: "Invitee"})
	channels := memory.NewChannelStore()
	channels.AttachUserStore(users)
	if err := users.UpdateUserLanguage(ctx, owner.ID, "de"); err != nil {
		t.Fatalf("set owner language: %v", err)
	}
	if err := users.UpdateUserLanguage(ctx, member.ID, "de-DE"); err != nil {
		t.Fatalf("set member language: %v", err)
	}
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "stage-a megagroup", Megagroup: true,
		MemberUserIDs: []int64{member.ID}, Date: periodMin - 100,
	})
	if err != nil {
		t.Fatalf("create megagroup: %v", err)
	}
	group := created.Channel
	t0 := periodMin + 2*3600
	t1 := periodMin + 86400 + 5*3600
	t2 := periodMin + 2*86400 + 7*3600
	text, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner.ID, ChannelID: group.ID, RandomID: 1, Message: "hello", Date: t0,
	})
	if err != nil {
		t.Fatalf("send text: %v", err)
	}
	if _, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner.ID, ChannelID: group.ID, RandomID: 2, Message: "photo", Date: t0 + 60,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto},
	}); err != nil {
		t.Fatalf("send photo: %v", err)
	}
	toDelete, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner.ID, ChannelID: group.ID, RandomID: 4, Message: "delete me", Date: t0 + 120,
	})
	if err != nil {
		t.Fatalf("send delete target: %v", err)
	}
	if _, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: member.ID, ChannelID: group.ID, RandomID: 3, Message: "member text", Date: t1,
	}); err != nil {
		t.Fatalf("send member text: %v", err)
	}
	if _, err := channels.InviteToChannel(ctx, group.ID, owner.ID, []int64{invitee.ID}, t1); err != nil {
		t.Fatalf("invite member: %v", err)
	}
	if _, err := channels.EditChannelMessage(ctx, domain.EditChannelMessageRequest{
		UserID: owner.ID, ChannelID: group.ID, ID: text.Message.ID, Message: "edited", EditDate: t2,
	}); err != nil {
		t.Fatalf("edit message: %v", err)
	}
	if _, err := channels.DeleteChannelMessages(ctx, domain.DeleteChannelMessagesRequest{
		UserID: owner.ID, ChannelID: group.ID, IDs: []int{toDelete.Message.ID}, Date: t2 + 60,
	}); err != nil {
		t.Fatalf("delete message: %v", err)
	}
	if _, err := channels.EditChannelBanned(ctx, domain.EditChannelBannedRequest{
		UserID: owner.ID, ChannelID: group.ID,
		Participant:  domain.Peer{Type: domain.PeerTypeUser, ID: invitee.ID},
		BannedRights: domain.ChannelBannedRights{ViewMessages: true, UntilDate: now + 3600},
		Date:         t2 + 120,
	}); err != nil {
		t.Fatalf("kick invitee: %v", err)
	}

	router := New(Config{}, Deps{
		Users:    appusers.NewService(users),
		Channels: appchannels.NewService(channels),
	}, zaptest.NewLogger(t), fixedClock{now: time.Unix(now, 0)})
	ctxOwner := WithUserID(ctx, owner.ID)
	stats, err := router.onStatsGetMegagroupStats(ctxOwner, &tg.StatsGetMegagroupStatsRequest{
		Channel: &tg.InputChannel{ChannelID: group.ID, AccessHash: group.AccessHash},
	})
	if err != nil {
		t.Fatalf("get megagroup stats: %v", err)
	}
	messagesGraph := decodeStatsGraph(t, stats.MessagesGraph)
	if !messagesGraph.Stacked || messagesGraph.Types["y0"] != "bar" {
		t.Fatalf("messages graph shape = %+v", messagesGraph)
	}
	if sumStatsValues(statsGraphColumnByLabel(t, messagesGraph, "Text")) != 2 ||
		sumStatsValues(statsGraphColumnByLabel(t, messagesGraph, "Photo")) != 1 ||
		sumStatsValues(statsGraphColumnByLabel(t, messagesGraph, "Service messages")) < 1 {
		t.Fatalf("messages graph names = %+v", messagesGraph.Names)
	}
	actions := decodeStatsGraph(t, stats.ActionsGraph)
	if !actions.Stacked || actions.Types["y0"] != "bar" {
		t.Fatalf("actions graph shape = %+v", actions)
	}
	if sumStatsValues(statsGraphColumnByLabel(t, actions, "Deleted messages")) != 1 ||
		sumStatsValues(statsGraphColumnByLabel(t, actions, "Edited messages")) != 1 ||
		sumStatsValues(statsGraphColumnByLabel(t, actions, "Blocked users")) != 1 {
		t.Fatalf("actions graph = %+v", actions)
	}
	hours := decodeStatsGraph(t, stats.TopHoursGraph)
	if got := statsGraphColumnByLabel(t, hours, "Messages"); len(got) != 24 || got[2] != 2 || got[5] != 1 {
		t.Fatalf("top hours = %v", got)
	}
	weekdays := decodeStatsGraph(t, stats.WeekdaysGraph)
	if got := statsGraphColumnByLabel(t, weekdays, "Messages"); len(got) != 7 || sumStatsValues(got) != 3 {
		t.Fatalf("weekdays = %v", got)
	}
	if len(stats.TopAdmins) != 1 || stats.TopAdmins[0].UserID != owner.ID ||
		stats.TopAdmins[0].Deleted != 1 || stats.TopAdmins[0].Kicked != 1 {
		t.Fatalf("top admins = %+v", stats.TopAdmins)
	}
	if len(stats.TopInviters) != 1 || stats.TopInviters[0].UserID != owner.ID || stats.TopInviters[0].Invitations != 1 {
		t.Fatalf("top inviters = %+v", stats.TopInviters)
	}
	seenUsers := make(map[int64]bool)
	for _, user := range stats.Users {
		switch typed := user.(type) {
		case *tg.User:
			seenUsers[typed.ID] = true
		}
	}
	if !seenUsers[owner.ID] || !seenUsers[member.ID] {
		t.Fatalf("hydrated users = %v, want owner and member", seenUsers)
	}
	languages := decodeStatsGraph(t, stats.LanguagesGraph)
	if !languages.Percentage || languages.Types["y0"] != "area" ||
		len(languages.Columns) != 2 || len(languages.Columns[0]) != 2 || languages.Columns[0][1] != "de" {
		t.Fatalf("megagroup languages graph = %+v", languages)
	}
	if values := statsGraphColumnByLabel(t, languages, "Followers"); len(values) != 1 || values[0] != 2 {
		t.Fatalf("megagroup language counts = %v, want [2] for active owner+member", values)
	}
	membersBySource := decodeStatsGraph(t, stats.NewMembersBySourceGraph)
	if !membersBySource.Stacked || membersBySource.Types["y0"] != "bar" {
		t.Fatalf("megagroup new-members-by-source graph = %+v", membersBySource)
	}
	if got := sumStatsValues(statsGraphColumnByLabel(t, membersBySource, "Admin add")); got != 1 {
		t.Fatalf("megagroup admin-add source count = %d, want 1", got)
	}
}

func TestStatsMessageEmotionBucketsAndPollSeries(t *testing.T) {
	ctx := context.Background()
	const now = 1_700_611_200
	periodMin := now - 7*86400
	users := memory.NewUserStore()
	owner, _ := users.Create(ctx, domain.User{AccessHash: 9301, Phone: "15550009301", FirstName: "Owner"})
	voterA, _ := users.Create(ctx, domain.User{AccessHash: 9302, Phone: "15550009302", FirstName: "VoterA"})
	voterB, _ := users.Create(ctx, domain.User{AccessHash: 9303, Phone: "15550009303", FirstName: "VoterB"})
	channels := memory.NewChannelStore()
	polls := memory.NewPollStore()
	channels.AttachPollStore(polls)
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "message poll stats", Broadcast: true,
		MemberUserIDs: []int64{voterA.ID, voterB.ID}, Date: periodMin - 100,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	t0 := periodMin + 3600
	t1 := periodMin + 86400 + 3600
	t2 := periodMin + 2*86400 + 3600
	const pollID int64 = 777
	if err := polls.CreatePoll(ctx, domain.PollDefinition{
		ID: pollID, CreatorUserID: owner.ID,
		Options: [][]byte{[]byte("a"), []byte("b")},
	}); err != nil {
		t.Fatalf("create poll: %v", err)
	}
	post, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner.ID, ChannelID: created.Channel.ID, RandomID: 1, Message: "poll", Date: t0,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPoll, Poll: &domain.MessagePoll{
			ID: pollID, Question: "q", Answers: []domain.MessagePollAnswer{{Text: "a"}, {Text: "b"}},
		}},
	})
	if err != nil {
		t.Fatalf("send poll message: %v", err)
	}
	if _, err := channels.SetChannelMessageReactions(ctx, domain.SetChannelMessageReactionsRequest{
		UserID: voterA.ID, ChannelID: created.Channel.ID, MessageID: post.Message.ID,
		Reactions: []domain.MessageReaction{{Type: domain.MessageReactionEmoji, Emoticon: "👍"}}, Date: t1,
	}); err != nil {
		t.Fatalf("positive reaction: %v", err)
	}
	if _, err := channels.SetChannelMessageReactions(ctx, domain.SetChannelMessageReactionsRequest{
		UserID: voterB.ID, ChannelID: created.Channel.ID, MessageID: post.Message.ID,
		Reactions: []domain.MessageReaction{{Type: domain.MessageReactionEmoji, Emoticon: "👎"}}, Date: t2,
	}); err != nil {
		t.Fatalf("negative reaction: %v", err)
	}
	if _, err := channels.VoteChannelMessagePoll(ctx, domain.VoteChannelMessagePollRequest{
		UserID: voterA.ID, ChannelID: created.Channel.ID, MessageID: post.Message.ID,
		Options: [][]byte{[]byte("a")}, Date: t0,
	}); err != nil {
		t.Fatalf("vote A first: %v", err)
	}
	if _, err := channels.VoteChannelMessagePoll(ctx, domain.VoteChannelMessagePollRequest{
		UserID: voterB.ID, ChannelID: created.Channel.ID, MessageID: post.Message.ID,
		Options: [][]byte{[]byte("b")}, Date: t1,
	}); err != nil {
		t.Fatalf("vote B: %v", err)
	}
	if _, err := channels.VoteChannelMessagePoll(ctx, domain.VoteChannelMessagePollRequest{
		UserID: voterA.ID, ChannelID: created.Channel.ID, MessageID: post.Message.ID,
		Options: [][]byte{[]byte("b")}, Date: t2,
	}); err != nil {
		t.Fatalf("vote A re-vote: %v", err)
	}
	router := New(Config{}, Deps{
		Users:    appusers.NewService(users),
		Channels: appchannels.NewService(channels),
		Polls:    apppolls.NewService(polls),
	}, zaptest.NewLogger(t), fixedClock{now: time.Unix(now, 0)})
	ctxOwner := WithUserID(ctx, owner.ID)
	inputChannel := &tg.InputChannel{ChannelID: created.Channel.ID, AccessHash: created.Channel.AccessHash}

	messageStats, err := router.onStatsGetMessageStats(ctxOwner, &tg.StatsGetMessageStatsRequest{
		Channel: inputChannel, MsgID: post.Message.ID,
	})
	if err != nil {
		t.Fatalf("get message stats: %v", err)
	}
	emotions := decodeStatsGraph(t, messageStats.ReactionsByEmotionGraph)
	if !emotions.Stacked || emotions.Names["y0"] != "Positive" || emotions.Names["y1"] != "Negative" || emotions.Names["y2"] != "Other" {
		t.Fatalf("message emotion graph = %+v", emotions)
	}
	pos := statsGraphColumnByLabel(t, emotions, "Positive")
	neg := statsGraphColumnByLabel(t, emotions, "Negative")
	xValues := statsGraphXValues(t, emotions)
	for i, x := range xValues {
		switch statsDayStart(int(x)) {
		case statsDayStart(t1):
			if pos[i] != 1 {
				t.Fatalf("positive reaction day = %d, want 1", pos[i])
			}
		case statsDayStart(t2):
			if neg[i] != 1 {
				t.Fatalf("negative reaction day = %d, want 1", neg[i])
			}
		}
	}

	pollStats, err := router.onStatsGetPollStats(ctxOwner, &tg.StatsGetPollStatsRequest{
		Peer:  &tg.InputPeerChannel{ChannelID: created.Channel.ID, AccessHash: created.Channel.AccessHash},
		MsgID: post.Message.ID,
	})
	if err != nil {
		t.Fatalf("get poll stats: %v", err)
	}
	votesGraph := decodeStatsGraph(t, pollStats.VotesGraph)
	votes := statsGraphColumnByLabel(t, votesGraph, "Votes")
	voteX := statsGraphXValues(t, votesGraph)
	if len(votes) != 7 {
		t.Fatalf("poll votes series len = %d, want 7 daily buckets", len(votes))
	}
	for i, x := range voteX {
		switch statsDayStart(int(x)) {
		case statsDayStart(t0):
			if votes[i] != 1 {
				t.Fatalf("original vote day = %d, want 1 from event history", votes[i])
			}
		case statsDayStart(t1):
			if votes[i] != 1 {
				t.Fatalf("voterB day = %d, want 1", votes[i])
			}
		case statsDayStart(t2):
			if votes[i] != 1 {
				t.Fatalf("voterA re-vote day = %d, want 1", votes[i])
			}
		}
	}
}

func TestStatsStoryEventTimeSeriesAndShares(t *testing.T) {
	ctx := context.Background()
	const now = 1_700_611_200
	periodMin := now - 7*86400
	users := memory.NewUserStore()
	owner, _ := users.Create(ctx, domain.User{AccessHash: 9401, Phone: "15550009401", FirstName: "StoryOwner"})
	viewer, _ := users.Create(ctx, domain.User{AccessHash: 9402, Phone: "15550009402", FirstName: "StoryViewer"})
	reposter, _ := users.Create(ctx, domain.User{AccessHash: 9403, Phone: "15550009403", FirstName: "Reposter"})
	channels := memory.NewChannelStore()
	storyStore := memory.NewStoryStore(channels)
	ownerPeer := domain.Peer{Type: domain.PeerTypeUser, ID: owner.ID}
	t0 := periodMin + 3600
	t1 := periodMin + 86400 + 3600
	t2 := periodMin + 2*86400 + 3600
	t3 := periodMin + 3*86400 + 3600
	created, err := storyStore.CreateStory(ctx, domain.StoryCreateRequest{
		Owner: ownerPeer, RandomID: 1, Date: t0, Period: 7 * 86400, Public: true,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto},
	})
	if err != nil {
		t.Fatalf("create story: %v", err)
	}
	if _, err := storyStore.IncrementViews(ctx, viewer.ID, ownerPeer, []int{created.Story.ID}, t1); err != nil {
		t.Fatalf("view story: %v", err)
	}
	if _, err := storyStore.SetReaction(ctx, reposter.ID, ownerPeer, created.Story.ID,
		&domain.MessageReaction{Type: domain.MessageReactionEmoji, Emoticon: "👍"}, t2); err != nil {
		t.Fatalf("react story: %v", err)
	}
	if _, err := storyStore.CreateStory(ctx, domain.StoryCreateRequest{
		Owner: domain.Peer{Type: domain.PeerTypeUser, ID: reposter.ID}, RandomID: 2, Date: t3, Period: 7 * 86400,
		Public: true, Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto},
		Forward: &domain.StoryForward{Source: ownerPeer, From: ownerPeer, StoryID: created.Story.ID},
	}); err != nil {
		t.Fatalf("create public repost: %v", err)
	}
	channelCreated, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "story forward channel", Broadcast: true, Date: t3,
	})
	if err != nil {
		t.Fatalf("create forward channel: %v", err)
	}
	publicChannel, err := channels.UpdateUsername(ctx, domain.UpdateChannelUsernameRequest{
		UserID: owner.ID, ChannelID: channelCreated.Channel.ID, Username: "stage_a_story_stats_dest",
	})
	if err != nil {
		t.Fatalf("make forward channel public: %v", err)
	}
	if _, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner.ID, ChannelID: publicChannel.ID, RandomID: 3, Message: "share", Date: t3,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindStory, Story: &domain.MessageStory{
			Peer: ownerPeer, ID: created.Story.ID,
		}},
	}); err != nil {
		t.Fatalf("send story message forward: %v", err)
	}
	router := New(Config{}, Deps{
		Users:    appusers.NewService(users),
		Channels: appchannels.NewService(channels),
		Stories:  appstories.NewService(storyStore),
	}, zaptest.NewLogger(t), fixedClock{now: time.Unix(now, 0)})
	ctxOwner := WithUserID(ctx, owner.ID)
	stats, err := router.onStatsGetStoryStats(ctxOwner, &tg.StatsGetStoryStatsRequest{
		Peer: &tg.InputPeerSelf{}, ID: created.Story.ID, Dark: true,
	})
	if err != nil {
		t.Fatalf("get story stats: %v", err)
	}
	viewsGraph := decodeStatsGraph(t, stats.ViewsGraph)
	if viewsGraph.Colors["y0"] != "#5CA5F2" {
		t.Fatalf("story dark palette = %+v", viewsGraph.Colors)
	}
	views := statsGraphColumnByLabel(t, viewsGraph, "Views")
	shares := statsGraphColumnByLabel(t, viewsGraph, "Shares")
	if sumStatsValues(views) != 2 || sumStatsValues(shares) != 2 {
		t.Fatalf("story views=%v shares=%v", views, shares)
	}
	emotions := decodeStatsGraph(t, stats.ReactionsByEmotionGraph)
	if sumStatsValues(statsGraphColumnByLabel(t, emotions, "Positive")) != 1 {
		t.Fatalf("story reactions = %+v", emotions)
	}
}

func TestStatsStoryGraphLoadDoesNotRecordViewerExposure(t *testing.T) {
	ctx := context.Background()
	const now = 1_700_611_200
	periodMin := now - 7*86400
	users := memory.NewUserStore()
	owner, _ := users.Create(ctx, domain.User{AccessHash: 9451, Phone: "15550009451", FirstName: "StoryStatsOwner"})
	viewer, _ := users.Create(ctx, domain.User{AccessHash: 9452, Phone: "15550009452", FirstName: "StoryStatsViewer"})
	channels := memory.NewChannelStore()
	storyStore := memory.NewStoryStore(channels)
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "story stats exposure", Broadcast: true,
		MemberUserIDs: []int64{viewer.ID}, Date: periodMin - 100,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelPeer := domain.Peer{Type: domain.PeerTypeChannel, ID: created.Channel.ID}
	createdStory, err := storyStore.CreateStory(ctx, domain.StoryCreateRequest{
		Owner: channelPeer, RandomID: 21, Date: periodMin + 100, Period: 7 * 86400, Public: true,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto},
	})
	if err != nil {
		t.Fatalf("create channel story: %v", err)
	}
	if _, err := storyStore.IncrementViews(ctx, viewer.ID, channelPeer, []int{createdStory.Story.ID}, periodMin+200); err != nil {
		t.Fatalf("view channel story: %v", err)
	}
	channelService := appchannels.NewService(channels)
	router := New(Config{}, Deps{
		Users:    appusers.NewService(users),
		Channels: channelService,
		Stories:  appstories.NewService(storyStore, appstories.WithChannelStoryAccess(channelService)),
	}, zaptest.NewLogger(t), fixedClock{now: time.Unix(now, 0)})
	ctxOwner := WithUserID(ctx, owner.ID)
	stats, err := router.onStatsGetStoryStats(ctxOwner, &tg.StatsGetStoryStatsRequest{
		Peer: &tg.InputPeerChannel{ChannelID: created.Channel.ID, AccessHash: created.Channel.AccessHash},
		ID:   createdStory.Story.ID,
	})
	if err != nil {
		t.Fatalf("get story stats: %v", err)
	}
	viewsGraph, ok := stats.ViewsGraph.(*tg.StatsGraph)
	if !ok {
		t.Fatalf("views graph = %T, want *tg.StatsGraph", stats.ViewsGraph)
	}
	token, hasToken := viewsGraph.GetZoomToken()
	if !hasToken || token == "" {
		t.Fatal("story views graph missing zoom token")
	}
	if _, err := router.onStatsLoadAsyncGraph(ctxOwner, &tg.StatsLoadAsyncGraphRequest{Token: token}); err != nil {
		t.Fatalf("load story views graph: %v", err)
	}
	viewerIDs, err := storyStore.ListStoryViewerIDs(ctx, channelPeer, createdStory.Story.ID, 10)
	if err != nil {
		t.Fatalf("list story viewers: %v", err)
	}
	for _, id := range viewerIDs {
		if id == owner.ID {
			t.Fatalf("story stats admin %d recorded as viewer/exposure: %v", owner.ID, viewerIDs)
		}
	}
}

func TestStatsLoadAsyncGraphRejectsMalformedTokens(t *testing.T) {
	ctx := WithUserID(context.Background(), 1)
	router := New(Config{}, Deps{}, zaptest.NewLogger(t), fixedClock{now: time.Unix(1_700_611_200, 0)})
	for _, token := range []string{"", "stale", strings.Repeat("a", maxStatsGraphTokenLength+1), "a.b"} {
		graph, err := router.onStatsLoadAsyncGraph(ctx, &tg.StatsLoadAsyncGraphRequest{Token: token})
		if err != nil {
			t.Fatalf("malformed token %q returned rpc error: %v", token, err)
		}
		if _, ok := graph.(*tg.StatsGraphError); !ok {
			t.Fatalf("malformed token %q = %T, want *tg.StatsGraphError", token, graph)
		}
	}
}
