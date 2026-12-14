package rpc

import (
	"context"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"github.com/iamxvbaba/td/tlprofile"
	"go.uber.org/zap/zaptest"

	appchannels "telesrv/internal/app/channels"
	appdialogs "telesrv/internal/app/dialogs"
	appusers "telesrv/internal/app/users"
	"telesrv/internal/domain"
	"telesrv/internal/store"
	"telesrv/internal/store/memory"
)

type feedTestTelemetry struct {
	mu       sync.Mutex
	calls    int
	lastKind domain.ClientTelemetryKind
}

func (f *feedTestTelemetry) Record(_ context.Context, userID int64, kind domain.ClientTelemetryKind, peer domain.Peer, subjectIDs []int64, payload any, createdAt time.Time) (domain.ClientTelemetryEvent, bool, error) {
	event, err := domain.NewClientTelemetryEvent(userID, kind, peer, subjectIDs, payload, createdAt)
	if err != nil {
		return domain.ClientTelemetryEvent{}, false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.lastKind = kind
	return event, true, nil
}

func (f *feedTestTelemetry) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type feedFixture struct {
	t         *testing.T
	ctx       context.Context
	router    *Router
	store     *memory.ChannelStore
	feed      *memory.FeedStore
	telemetry *feedTestTelemetry
	owner     domain.User
	viewer    domain.User
}

func newFeedFixture(t *testing.T) *feedFixture {
	t.Helper()
	ctx := context.Background()
	userStore := memory.NewUserStore()
	owner, err := userStore.Create(ctx, domain.User{AccessHash: 900001, Phone: "15550090001", FirstName: "Owner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	viewer, err := userStore.Create(ctx, domain.User{AccessHash: 900002, Phone: "15550090002", FirstName: "Viewer"})
	if err != nil {
		t.Fatalf("create viewer: %v", err)
	}
	channelStore := memory.NewChannelStore()
	feedStore := memory.NewFeedStore()
	telemetry := &feedTestTelemetry{}
	router := New(Config{}, Deps{
		Users:           appusers.NewService(userStore),
		Channels:        appchannels.NewService(channelStore),
		Dialogs:         appdialogs.NewService(memory.NewDialogStore(), channelStore),
		Feed:            feedStore,
		ClientTelemetry: telemetry,
		// The News gate fails closed on an unset mode.
		NewsFeed: domain.NewsFeedEnabled,
	}, zaptest.NewLogger(t), clock.System)
	return &feedFixture{
		t: t, ctx: ctx, router: router, store: channelStore, feed: feedStore,
		telemetry: telemetry, owner: owner, viewer: viewer,
	}
}

func (f *feedFixture) channels() *appchannels.Service {
	return appchannels.NewService(f.store)
}

// broadcast creates a broadcast channel owned by ownerID, publishes a username
// when non-empty, and returns the channel.
func (f *feedFixture) broadcast(ownerID int64, username, title string) domain.Channel {
	f.t.Helper()
	created, err := f.channels().CreateChannel(f.ctx, ownerID, domain.CreateChannelRequest{
		Title:     title,
		Broadcast: true,
		Date:      1700000000,
	})
	if err != nil {
		f.t.Fatalf("create broadcast %q: %v", title, err)
	}
	if username != "" {
		if _, err := f.channels().UpdateUsername(f.ctx, ownerID, domain.UpdateChannelUsernameRequest{
			UserID:    ownerID,
			ChannelID: created.Channel.ID,
			Username:  username,
		}); err != nil {
			f.t.Fatalf("publish username %q: %v", username, err)
		}
	}
	return created.Channel
}

func (f *feedFixture) post(channelID, ownerID int64, randomID int64, body string, date int) domain.ChannelMessage {
	f.t.Helper()
	sent, err := f.channels().SendMessage(f.ctx, ownerID, domain.SendChannelMessageRequest{
		ChannelID: channelID,
		RandomID:  randomID,
		Message:   body,
		Date:      date,
	})
	if err != nil {
		f.t.Fatalf("send post %q: %v", body, err)
	}
	return sent.Message
}

func (f *feedFixture) viewerCtx() context.Context {
	return WithUserID(f.ctx, f.viewer.ID)
}

func TestFeedGetFeedRoundTripAndCursor(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.viewer.ID, "", "Feed Channel")
	f.post(channel.ID, f.viewer.ID, 1, "one", 1700000100)
	f.post(channel.ID, f.viewer.ID, 2, "two", 1700000200)
	f.post(channel.ID, f.viewer.ID, 3, "three", 1700000300)

	first, err := f.router.onFeedGetFeed(f.viewerCtx(), &tg.FeedGetFeedRequest{Limit: 2})
	if err != nil {
		t.Fatalf("getFeed first page: %v", err)
	}
	page, ok := first.(*tg.FeedFeedMessages)
	if !ok {
		t.Fatalf("first page = %T, want feed.feedMessages", first)
	}
	if len(page.Messages) != 2 || len(page.Chats) != 1 {
		t.Fatalf("first page messages=%d chats=%d, want 2/1", len(page.Messages), len(page.Chats))
	}
	firstMsg, ok := page.Messages[0].(*tg.Message)
	if !ok || firstMsg.Message != "three" {
		t.Fatalf("first message = %#v, want newest 'three'", page.Messages[0])
	}
	maxPosition, ok := page.GetMaxPosition()
	if !ok || maxPosition.Date != 1700000300 {
		t.Fatalf("max_position = %+v ok %v, want date 1700000300", maxPosition, ok)
	}
	minPosition, ok := page.GetMinPosition()
	if !ok || minPosition.Date != 1700000200 {
		t.Fatalf("min_position = %+v ok %v, want date 1700000200", minPosition, ok)
	}

	secondReq := &tg.FeedGetFeedRequest{Limit: 2}
	secondReq.SetOffsetPosition(minPosition)
	second, err := f.router.onFeedGetFeed(f.viewerCtx(), secondReq)
	if err != nil {
		t.Fatalf("getFeed second page: %v", err)
	}
	secondPage, ok := second.(*tg.FeedFeedMessages)
	if !ok {
		t.Fatalf("second page = %T, want feed.feedMessages", second)
	}
	if len(secondPage.Messages) != 1 {
		t.Fatalf("second page messages=%d, want 1", len(secondPage.Messages))
	}
	if msg := secondPage.Messages[0].(*tg.Message); msg.Message != "one" {
		t.Fatalf("second page message = %q, want 'one'", msg.Message)
	}

	// add_offset skips one extra entry after the anchor.
	thirdReq := &tg.FeedGetFeedRequest{Limit: 2, AddOffset: 1}
	thirdReq.SetOffsetPosition(maxPosition)
	third, err := f.router.onFeedGetFeed(f.viewerCtx(), thirdReq)
	if err != nil {
		t.Fatalf("getFeed add_offset page: %v", err)
	}
	thirdPage := third.(*tg.FeedFeedMessages)
	if len(thirdPage.Messages) != 1 {
		t.Fatalf("add_offset page messages=%d, want 1", len(thirdPage.Messages))
	}
	if msg := thirdPage.Messages[0].(*tg.Message); msg.Message != "one" {
		t.Fatalf("add_offset page message = %q, want 'one'", msg.Message)
	}
}

func TestFeedGetFeedNotModified(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.viewer.ID, "", "Feed Channel")
	f.post(channel.ID, f.viewer.ID, 1, "one", 1700000100)

	first, err := f.router.onFeedGetFeed(f.viewerCtx(), &tg.FeedGetFeedRequest{Limit: 10})
	if err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	page := first.(*tg.FeedFeedMessages)
	positions := make([]feedPos, 0, len(page.Messages))
	for _, message := range page.Messages {
		msg := message.(*tg.Message)
		positions = append(positions, feedPos{
			date:     msg.Date,
			peerType: domain.PeerTypeChannel,
			peerID:   msg.PeerID.(*tg.PeerChannel).ChannelID,
			id:       msg.ID,
		})
	}
	// The response settings echo the effective source selection (the legacy
	// filter_id) with no archive exclusion. The chats channel ids come from the
	// first page's Chats vector.
	chatIDs := make([]int64, 0, len(page.Chats))
	for _, chat := range page.Chats {
		if channel, ok := chat.(*tg.Channel); ok {
			chatIDs = append(chatIDs, channel.ID)
		}
	}
	sort.Slice(chatIDs, func(i, j int) bool { return chatIDs[i] < chatIDs[j] })
	hash := feedResponseHash(0, positions, feedPos{}, false, store.FeedSettings{FilterIDs: []int{0}}, []int{0}, chatIDs)
	result, err := f.router.onFeedGetFeed(f.viewerCtx(), &tg.FeedGetFeedRequest{Limit: 10, Hash: hash})
	if err != nil {
		t.Fatalf("getFeed with hash: %v", err)
	}
	if _, ok := result.(*tg.FeedFeedMessagesNotModified); !ok {
		t.Fatalf("getFeed with matching hash = %T, want feedMessagesNotModified", result)
	}
}

func TestFeedReadFeedEmitsUpdate(t *testing.T) {
	f := newFeedFixture(t)
	position := tg.FeedPosition{Date: 1700000300, Peer: &tg.PeerChannel{ChannelID: 555}, ID: 7}
	result, err := f.router.onFeedReadFeed(f.viewerCtx(), &tg.FeedReadFeedRequest{FilterID: 3, MaxPosition: position})
	if err != nil {
		t.Fatalf("readFeed: %v", err)
	}
	updates, ok := result.(*tg.Updates)
	if !ok || len(updates.Updates) != 1 {
		t.Fatalf("readFeed = %T %+v, want one update", result, result)
	}
	update, ok := updates.Updates[0].(*tg.UpdateReadFeed)
	if !ok || update.FilterID != 3 || update.MaxPosition.Date != 1700000300 {
		t.Fatalf("readFeed update = %#v, want filter 3 / date 1700000300", updates.Updates[0])
	}
	stored, found, err := f.feed.GetFeedReadState(f.ctx, f.viewer.ID, 3)
	if err != nil || !found {
		t.Fatalf("stored read state found=%v err=%v, want persisted", found, err)
	}
	if stored.Peer.Type != domain.PeerTypeChannel || stored.Peer.ID != 555 || stored.MsgID != 7 {
		t.Fatalf("stored read state = %+v, want channel 555 msg 7", stored)
	}
}

func TestFeedLikeDislikeIdempotent(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.viewer.ID, "", "Feedback Channel")
	peer := &tg.InputPeerChannel{ChannelID: channel.ID, AccessHash: channel.AccessHash}
	for i := 0; i < 2; i++ {
		ok, err := f.router.onFeedLikePost(f.viewerCtx(), &tg.FeedLikePostRequest{Peer: peer, MsgID: 9})
		if err != nil || !ok {
			t.Fatalf("like call %d = %v, %v", i, ok, err)
		}
	}
	kind, found, err := f.feed.GetFeedPostFeedback(f.ctx, f.viewer.ID, domain.Peer{Type: domain.PeerTypeChannel, ID: channel.ID}, 9)
	if err != nil || !found || kind != store.FeedFeedbackLike {
		t.Fatalf("feedback = %q found=%v err=%v, want like", kind, found, err)
	}
	if _, err := f.router.onFeedDislikePost(f.viewerCtx(), &tg.FeedDislikePostRequest{Peer: peer, MsgID: 9}); err != nil {
		t.Fatalf("dislike: %v", err)
	}
	kind, _, _ = f.feed.GetFeedPostFeedback(f.ctx, f.viewer.ID, domain.Peer{Type: domain.PeerTypeChannel, ID: channel.ID}, 9)
	if kind != store.FeedFeedbackDislike {
		t.Fatalf("feedback after dislike = %q, want dislike", kind)
	}
	if _, err := f.router.onFeedLikePost(f.viewerCtx(), &tg.FeedLikePostRequest{Peer: peer, MsgID: 0}); !tgerr.Is(err, "MESSAGE_ID_INVALID") {
		t.Fatalf("like msg 0 err = %v, want MESSAGE_ID_INVALID", err)
	}
}

func TestFeedInterestCategoriesGetSetValidation(t *testing.T) {
	f := newFeedFixture(t)
	got, err := f.router.onFeedGetInterestCategories(f.viewerCtx(), &tg.FeedGetInterestCategoriesRequest{})
	if err != nil {
		t.Fatalf("getInterestCategories: %v", err)
	}
	categories, ok := got.(*tg.FeedInterestCategories)
	if !ok || len(categories.Categories) == 0 || len(categories.Selected) != 0 {
		t.Fatalf("categories = %#v, want non-empty catalog and empty selection", got)
	}
	hash := feedInterestCategoriesHash(nil)
	notModified, err := f.router.onFeedGetInterestCategories(f.viewerCtx(), &tg.FeedGetInterestCategoriesRequest{Hash: hash})
	if err != nil {
		t.Fatalf("getInterestCategories with hash: %v", err)
	}
	if _, ok := notModified.(*tg.FeedInterestCategoriesNotModified); !ok {
		t.Fatalf("matching hash returned %T, want notModified", notModified)
	}

	if ok, err := f.router.onFeedSetInterestCategories(f.viewerCtx(), &tg.FeedSetInterestCategoriesRequest{CategoryIDs: []int{2, 1, 2}}); err != nil || !ok {
		t.Fatalf("setInterestCategories = %v, %v", ok, err)
	}
	got, err = f.router.onFeedGetInterestCategories(f.viewerCtx(), &tg.FeedGetInterestCategoriesRequest{})
	if err != nil {
		t.Fatalf("getInterestCategories after set: %v", err)
	}
	selected := got.(*tg.FeedInterestCategories).Selected
	if len(selected) != 2 || selected[0] != 1 || selected[1] != 2 {
		t.Fatalf("selected = %v, want [1 2]", selected)
	}
	if _, err := f.router.onFeedSetInterestCategories(f.viewerCtx(), &tg.FeedSetInterestCategoriesRequest{CategoryIDs: []int{999}}); !tgerr.Is(err, "CATEGORY_INVALID") {
		t.Fatalf("set unknown category err = %v, want CATEGORY_INVALID", err)
	}
}

func TestFeedGetForYouBounded(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.owner.ID, "for_you_public", "For You Public")
	f.post(channel.ID, f.owner.ID, 1, "alpha story", 1700000100)
	f.post(channel.ID, f.owner.ID, 2, "beta story", 1700000200)

	result, err := f.router.onFeedGetForYou(f.viewerCtx(), &tg.FeedGetForYouRequest{Limit: 2, Refresh: true})
	if err != nil {
		t.Fatalf("getForYou: %v", err)
	}
	if result == nil || len(result.Items) == 0 || len(result.Items) > 2 {
		t.Fatalf("getForYou items = %d, want 1..2", len(result.Items))
	}
	if _, ok := result.Items[0].(*tg.FeedItemInterestCategories); !ok {
		t.Fatalf("getForYou first item = %T, want the feedItemInterestCategories prompt", result.Items[0])
	}
	if len(result.Chats) != 1 {
		t.Fatalf("getForYou chats = %d, want 1", len(result.Chats))
	}
	if _, ok := result.GetRecommendationID(); !ok {
		t.Fatalf("getForYou recommendation_id not set")
	}

	req := &tg.FeedGetForYouRequest{Limit: 10}
	req.SetQuery("alpha")
	filtered, err := f.router.onFeedGetForYou(f.viewerCtx(), req)
	if err != nil {
		t.Fatalf("getForYou filtered: %v", err)
	}
	if len(filtered.Items) != 1 {
		t.Fatalf("query-filtered items = %d, want 1", len(filtered.Items))
	}
	item, ok := filtered.Items[0].(*tg.FeedItemMessage)
	if !ok || item.Message.(*tg.Message).Message != "alpha story" {
		t.Fatalf("query-filtered item = %#v, want alpha story", filtered.Items[0])
	}
}

func TestFeedReportFeedEventsBounded(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.viewer.ID, "", "Events Channel")
	peer := &tg.InputPeerChannel{ChannelID: channel.ID, AccessHash: channel.AccessHash}
	ok, err := f.router.onMessagesReportFeedEvents(f.viewerCtx(), &tg.MessagesReportFeedEventsRequest{
		Events: []tg.InputFeedEvent{
			{Peer: peer, MsgID: 1, Action: "view", Surface: "feed"},
			{Peer: peer, MsgID: 2, Action: "like", Surface: "foryou"},
		},
	})
	if err != nil || !ok {
		t.Fatalf("reportFeedEvents = %v, %v", ok, err)
	}
	if f.telemetry.callCount() != 1 {
		t.Fatalf("telemetry calls = %d, want 1", f.telemetry.callCount())
	}
	if _, err := f.router.onMessagesReportFeedEvents(f.viewerCtx(), &tg.MessagesReportFeedEventsRequest{}); !tgerr.Is(err, "LIMIT_INVALID") {
		t.Fatalf("empty events err = %v, want LIMIT_INVALID", err)
	}
	tooMany := make([]tg.InputFeedEvent, domain.MaxFeedEvents+1)
	for i := range tooMany {
		tooMany[i] = tg.InputFeedEvent{Peer: peer, MsgID: i + 1}
	}
	if _, err := f.router.onMessagesReportFeedEvents(f.viewerCtx(), &tg.MessagesReportFeedEventsRequest{Events: tooMany}); !tgerr.Is(err, "LIMIT_INVALID") {
		t.Fatalf("too many events err = %v, want LIMIT_INVALID", err)
	}
	if _, err := f.router.onMessagesReportFeedEvents(f.viewerCtx(), &tg.MessagesReportFeedEventsRequest{
		Events: []tg.InputFeedEvent{{Peer: peer, MsgID: 1, Action: string(make([]byte, domain.MaxFeedEventStringLength+1))}},
	}); !tgerr.Is(err, "LIMIT_INVALID") {
		t.Fatalf("oversized action err = %v, want LIMIT_INVALID", err)
	}
}

func feedPageTexts(t *testing.T, page tg.FeedFeedMessagesClass) []string {
	t.Helper()
	messages, ok := page.(*tg.FeedFeedMessages)
	if !ok {
		t.Fatalf("page = %T, want feed.feedMessages", page)
	}
	out := make([]string, 0, len(messages.Messages))
	for _, item := range messages.Messages {
		msg, ok := item.(*tg.Message)
		if !ok {
			t.Fatalf("message = %T, want *tg.Message", item)
		}
		out = append(out, msg.Message)
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A negative add_offset with an explicit cursor loads a window AROUND the
// anchor: |add_offset| entries above it and the rest below. This is the shape
// the iOS and web "Added" feed use for their initial page; the server must not
// reject it.
func TestFeedGetFeedNegativeAddOffsetWindowAroundAnchor(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.viewer.ID, "", "Around Anchor")
	f.post(channel.ID, f.viewer.ID, 1, "one", 1700000100)
	f.post(channel.ID, f.viewer.ID, 2, "two", 1700000200)
	anchor := f.post(channel.ID, f.viewer.ID, 3, "three", 1700000300)
	f.post(channel.ID, f.viewer.ID, 4, "four", 1700000400)
	f.post(channel.ID, f.viewer.ID, 5, "five", 1700000500)

	req := &tg.FeedGetFeedRequest{Limit: 4, AddOffset: -2}
	req.SetOffsetPosition(feedPos{date: anchor.Date, peerType: domain.PeerTypeChannel, peerID: channel.ID, id: anchor.ID}.tg())
	page, err := f.router.onFeedGetFeed(f.viewerCtx(), req)
	if err != nil {
		t.Fatalf("getFeed around anchor: %v", err)
	}
	// The two entries at/above the anchor on its newer side (four and the anchor
	// three) and the two below (two, one), newest first.
	if got, want := feedPageTexts(t, page), []string{"four", "three", "two", "one"}; !equalStrings(got, want) {
		t.Fatalf("around window = %v, want %v", got, want)
	}
}

// offset_to_max_read with a negative add_offset is the exact first-page request
// the clients send (filter_id 0, add_offset -limit/2, limit 100). It must center
// the page on the stored read mark instead of failing with LIMIT_INVALID.
func TestFeedGetFeedOffsetToMaxReadNegativeAddOffsetWindow(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.viewer.ID, "", "Read Window")
	f.post(channel.ID, f.viewer.ID, 1, "one", 1700000100)
	f.post(channel.ID, f.viewer.ID, 2, "two", 1700000200)
	readMark := f.post(channel.ID, f.viewer.ID, 3, "three", 1700000300)
	f.post(channel.ID, f.viewer.ID, 4, "four", 1700000400)
	f.post(channel.ID, f.viewer.ID, 5, "five", 1700000500)
	if err := f.feed.SetFeedReadState(f.ctx, store.FeedReadState{
		UserID: f.viewer.ID, FilterID: 0,
		Date: readMark.Date, Peer: domain.Peer{Type: domain.PeerTypeChannel, ID: channel.ID}, MsgID: readMark.ID,
	}); err != nil {
		t.Fatalf("SetFeedReadState: %v", err)
	}

	req := &tg.FeedGetFeedRequest{Limit: 4, AddOffset: -2}
	req.SetOffsetToMaxRead(true)
	page, err := f.router.onFeedGetFeed(f.viewerCtx(), req)
	if err != nil {
		t.Fatalf("getFeed offset_to_max_read: %v", err)
	}
	if got, want := feedPageTexts(t, page), []string{"four", "three", "two", "one"}; !equalStrings(got, want) {
		t.Fatalf("offset_to_max_read window = %v, want %v", got, want)
	}
}

// A negative add_offset whose magnitude reaches past the limit loads newer posts
// above the anchor (the clients' "load newer").
func TestFeedGetFeedNegativeAddOffsetPagesNewer(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.viewer.ID, "", "Page Newer")
	f.post(channel.ID, f.viewer.ID, 1, "one", 1700000100)
	f.post(channel.ID, f.viewer.ID, 2, "two", 1700000200)
	f.post(channel.ID, f.viewer.ID, 3, "three", 1700000300)
	f.post(channel.ID, f.viewer.ID, 4, "four", 1700000400)
	anchor := f.post(channel.ID, f.viewer.ID, 5, "five", 1700000500)
	f.post(channel.ID, f.viewer.ID, 6, "six", 1700000600)

	req := &tg.FeedGetFeedRequest{Limit: 2, AddOffset: -2}
	req.SetOffsetPosition(feedPos{date: anchor.Date, peerType: domain.PeerTypeChannel, peerID: channel.ID, id: anchor.ID}.tg())
	page, err := f.router.onFeedGetFeed(f.viewerCtx(), req)
	if err != nil {
		t.Fatalf("getFeed page newer: %v", err)
	}
	// The two newest entries at/above the anchor, newest first.
	if got, want := feedPageTexts(t, page), []string{"six", "five"}; !equalStrings(got, want) {
		t.Fatalf("newer page = %v, want %v", got, want)
	}
}

// A large negative add_offset is a cursor offset, not a rejection: it is clamped
// and simply yields an empty page when it reaches past the newest post.
func TestFeedGetFeedLargeNegativeAddOffsetNotRejected(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.viewer.ID, "", "Negative AddOffset")
	f.post(channel.ID, f.viewer.ID, 1, "one", 1700000100)
	f.post(channel.ID, f.viewer.ID, 2, "two", 1700000200)
	anchor := f.post(channel.ID, f.viewer.ID, 3, "three", 1700000300)

	req := &tg.FeedGetFeedRequest{Limit: 10, AddOffset: -domain.MaxMessageHistoryAddOffset * 10}
	req.SetOffsetPosition(feedPos{date: anchor.Date, peerType: domain.PeerTypeChannel, peerID: channel.ID, id: anchor.ID}.tg())
	if _, err := f.router.onFeedGetFeed(f.viewerCtx(), req); err != nil {
		t.Fatalf("getFeed with a large negative add_offset: %v", err)
	}
}

// A huge positive add_offset is clamped, not rejected or overflowed.
func TestFeedGetFeedHugePositiveAddOffsetClamped(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.viewer.ID, "", "Huge AddOffset")
	f.post(channel.ID, f.viewer.ID, 1, "one", 1700000100)
	if _, err := f.router.onFeedGetFeed(f.viewerCtx(), &tg.FeedGetFeedRequest{Limit: 10, AddOffset: 1 << 30}); err != nil {
		t.Fatalf("getFeed with a huge add_offset: %v", err)
	}
}

func feedWindowMsgs(ids ...int) []domain.ChannelMessage {
	out := make([]domain.ChannelMessage, 0, len(ids))
	for _, id := range ids {
		out = append(out, domain.ChannelMessage{ChannelID: 1, ID: id, Date: id * 100})
	}
	return out
}

func feedWindowIDs(list []domain.ChannelMessage) []int {
	out := make([]int, 0, len(list))
	for _, message := range list {
		out = append(out, message.ID)
	}
	return out
}

// feedPageWindow is the pure paging split: backward/around/forward plus the
// no-anchor degenerate path. Candidates are newest-first [5,4,3,2,1]; the anchor
// is id 3's position when hasAnchor is set.
func TestFeedPageWindowModes(t *testing.T) {
	candidates := feedWindowMsgs(5, 4, 3, 2, 1)
	anchor := feedPos{date: 300, peerType: domain.PeerTypeChannel, peerID: 1, id: 3}
	cases := []struct {
		name      string
		hasAnchor bool
		addOffset int
		limit     int
		want      []int
	}{
		{"backward", true, 0, 2, []int{2, 1}},
		{"backward-skip", true, 1, 2, []int{1}},
		{"backward-past-end", true, 5, 2, nil},
		{"around-one-above", true, -1, 3, []int{3, 2, 1}},
		{"around-two-above", true, -2, 4, []int{4, 3, 2, 1}},
		{"forward-overlap-anchor", true, -2, 2, []int{4, 3}},
		{"forward-offset", true, -3, 2, []int{5, 4}},
		{"no-anchor-negative-serves-top", false, -2, 2, []int{5, 4}},
		{"no-anchor-skip", false, 2, 2, []int{3, 2}},
		{"no-anchor-past-end", false, 10, 2, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := feedWindowIDs(feedPageWindow(candidates, anchor, tc.hasAnchor, tc.addOffset, tc.limit))
			if len(got) != len(tc.want) {
				t.Fatalf("page = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("page = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

func feedForYouPostCount(feed *tg.FeedForYouFeed) int {
	n := 0
	for _, item := range feed.Items {
		switch it := item.(type) {
		case *tg.FeedItemMessage:
			n++
		case *tg.FeedItemMessageGroup:
			n += len(it.Messages)
		}
	}
	return n
}

// The For-You feed serves the viewer's joined-channel posts, and its search
// matches post body text (not channel titles/usernames).
func TestFeedGetForYouServesPostsAndBodySearch(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.viewer.ID, "", "Teleram News")
	f.post(channel.ID, f.viewer.ID, 1, "Hi! First news post", 1700000100)

	feed, err := f.router.onFeedGetForYou(f.viewerCtx(), &tg.FeedGetForYouRequest{Limit: 50})
	if err != nil {
		t.Fatalf("getForYou: %v", err)
	}
	if got := feedForYouPostCount(feed); got == 0 {
		t.Fatalf("getForYou returned no posts: %+v", feed)
	}

	byBody := &tg.FeedGetForYouRequest{Limit: 50}
	byBody.SetQuery("news")
	feed, err = f.router.onFeedGetForYou(f.viewerCtx(), byBody)
	if err != nil {
		t.Fatalf("getForYou search body: %v", err)
	}
	if got := feedForYouPostCount(feed); got == 0 {
		t.Fatalf("getForYou search %q found no posts: %+v", "news", feed)
	}

	byTitle := &tg.FeedGetForYouRequest{Limit: 50}
	byTitle.SetQuery("teleram")
	feed, err = f.router.onFeedGetForYou(f.viewerCtx(), byTitle)
	if err != nil {
		t.Fatalf("getForYou search title: %v", err)
	}
	if got := feedForYouPostCount(feed); got != 0 {
		t.Fatalf("getForYou search %q matched %d posts, want 0 (only post bodies are searched)", "teleram", got)
	}
}

func TestFeedGetFeedRegisteredAtCanonicalLayer(t *testing.T) {
	r := New(Config{}, Deps{NewsFeed: domain.NewsFeedEnabled}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 1000000001)
	result, method := dispatchExactLayerRPCTest(t, r, ctx, tlprofile.ProfileCanonical, &tg.FeedGetFeedRequest{Limit: 20})
	if method != "feed.getFeed" {
		t.Fatalf("dispatched method = %q, want feed.getFeed", method)
	}
	if result == nil {
		t.Fatal("feed.getFeed dispatch returned nil result")
	}
}
