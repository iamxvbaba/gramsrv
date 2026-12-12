package rpc

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"github.com/iamxvbaba/td/tlprofile"
	"go.uber.org/zap/zaptest"

	appchannels "telesrv/internal/app/channels"
	simbindapp "telesrv/internal/app/simbind"
	appusers "telesrv/internal/app/users"
	"telesrv/internal/domain"
	"telesrv/internal/store"
	"telesrv/internal/store/memory"
)

// Layer 237 is the canonical profile. The server must admit it, keep it as the
// session default and never clamp it to an older profile.
func TestLayer237IsSupportedCanonicalProfile(t *testing.T) {
	profile, ok := tlprofile.ResolveProfile(237)
	if !ok || profile != tlprofile.Profile237 {
		t.Fatalf("ResolveProfile(237) = %d, %v, want Profile237", profile, ok)
	}
	if !isSupportedLayer(237) {
		t.Fatal("isSupportedLayer(237) = false, want true")
	}
	if isSupportedLayer(238) {
		t.Fatal("isSupportedLayer(238) = true, want false for an ungenerated future layer")
	}
	if int(tlprofile.ProfileCanonical) != 237 {
		t.Fatalf("canonical profile = %d, want 237", tlprofile.ProfileCanonical)
	}
	if currentClientLayer != 237 {
		t.Fatalf("currentClientLayer = %d, want 237", currentClientLayer)
	}
}

// Every Layer 237 method must be explicitly registered so a Layer 237 client
// gets a scoped error instead of the unhandled-RPC compatibility trace.
func TestLayer237MethodsRegistered(t *testing.T) {
	r := New(Config{}, Deps{}, zaptest.NewLogger(t), clock.System)
	methods := []tlprofile.SemanticID{
		tlprofile.SemanticMethodFeedGetSettings,
		tlprofile.SemanticMethodFeedSetSelectedTab,
		tlprofile.SemanticMethodFeedSetExpandedView,
		tlprofile.SemanticMethodFeedSetForYouSettings,
		tlprofile.SemanticMethodFeedGetHiddenChannels,
		tlprofile.SemanticMethodFeedSetChannelHidden,
		tlprofile.SemanticMethodFeedTranslatePosts,
		tlprofile.SemanticMethodAccountRequestSimBind,
		tlprofile.SemanticMethodAccountConfirmSimBind,
		tlprofile.SemanticMethodAccountRequestSimBindOutbound,
		tlprofile.SemanticMethodAccountConfirmSimBindOutbound,
		tlprofile.SemanticMethodAccountGetSimBindState,
		tlprofile.SemanticMethodAccountReportSimState,
		tlprofile.SemanticMethodAccountReportSimBindDiagnostics,
	}
	for _, method := range methods {
		if !r.dispatcher.Has(method) {
			t.Fatalf("Layer 237 method %#016x is not registered", uint64(method))
		}
	}
}

// The SIM-bind family fails closed with a scoped error when no service is wired.
func TestLayer237SimBindFailsClosedWithoutBackend(t *testing.T) {
	r := New(Config{}, Deps{}, zaptest.NewLogger(t), clock.System)
	key := [8]byte{2}
	ctx := WithAuthKeyID(WithUserID(context.Background(), 7), key)
	request := &tg.AccountGetSimBindStateRequest{}
	body := encodeExactLayerRPC(t, tlprofile.ProfileCanonical, request)
	admitted, err := r.AdmitLayer(tlprofile.ProfileCanonical, &body, tlprofile.Limits{})
	if err != nil {
		t.Fatalf("admit canonical %T: %v", request, err)
	}
	if _, _, err := r.DispatchAdmitted(ctx, key, 1, 0, 1, admitted); !tgerr.Is(err, "SIM_BIND_UNAVAILABLE") {
		t.Fatalf("dispatch canonical %T err = %v, want SIM_BIND_UNAVAILABLE", request, err)
	}
}

// The SIM-bind state machine round-trips through the rpc handlers: request issues
// a hash, confirm verifies the deployment code and binds the SIM as primary.
func TestLayer237SimBindRoundTrip(t *testing.T) {
	service := simbindapp.New(simbindapp.Config{Store: memory.NewSIMBindStore(), Code: "12345", Clock: clock.System.Now, ProjectPrimary: true})
	r := New(Config{}, Deps{SIMBind: service}, zaptest.NewLogger(t), clock.System)
	// A session auth key so the ProjectPrimary bind records a primary session.
	ctx := WithAuthKeyID(WithUserID(context.Background(), 7), [8]byte{0x01})

	sent, err := r.onAccountRequestSimBind(ctx, &tg.AccountRequestSimBindRequest{})
	if err != nil {
		t.Fatalf("requestSimBind: %v", err)
	}
	code, ok := sent.(*tg.AuthSentCode)
	if !ok || code.PhoneCodeHash == "" {
		t.Fatalf("requestSimBind result = %#v", sent)
	}

	if _, err := r.onAccountConfirmSimBind(ctx, &tg.AccountConfirmSimBindRequest{PhoneCodeHash: code.PhoneCodeHash, PhoneCode: "00000"}); !tgerr.Is(err, "PHONE_CODE_INVALID") {
		t.Fatalf("wrong code err = %v, want PHONE_CODE_INVALID", err)
	}

	updates, err := r.onAccountConfirmSimBind(ctx, &tg.AccountConfirmSimBindRequest{PhoneCodeHash: code.PhoneCodeHash, PhoneCode: "12345"})
	if err != nil {
		t.Fatalf("confirmSimBind: %v", err)
	}
	if !simBindUpdatesBound(updates) {
		t.Fatalf("confirmSimBind updates = %#v, want a bound updateSimBindState", updates)
	}

	state, err := service.GetState(ctx, 7)
	if err != nil {
		t.Fatalf("GetState: %v", err)
	}
	if !state.Bound || !state.Primary {
		t.Fatalf("state = %#v, want bound primary", state)
	}
}

func simBindUpdatesBound(updates tg.UpdatesClass) bool {
	value, ok := updates.(*tg.Updates)
	if !ok {
		return false
	}
	for _, update := range value.Updates {
		if simBind, ok := update.(*tg.UpdateSimBindState); ok && simBind.State.GetBound() {
			return true
		}
	}
	return false
}

// The outbound challenge flow binds the SIM once the token is confirmed.
func TestLayer237SimBindOutboundRoundTrip(t *testing.T) {
	service := simbindapp.New(simbindapp.Config{Store: memory.NewSIMBindStore(), Code: "12345", Clock: clock.System.Now, ProjectPrimary: true})
	r := New(Config{}, Deps{SIMBind: service}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 9)

	challenge, err := r.onAccountRequestSimBindOutbound(ctx, &tg.AccountRequestSimBindOutboundRequest{})
	if err != nil || challenge.Token == "" {
		t.Fatalf("requestSimBindOutbound = %#v, %v", challenge, err)
	}
	if _, err := r.onAccountConfirmSimBindOutbound(ctx, &tg.AccountConfirmSimBindOutboundRequest{Token: "nope"}); !tgerr.Is(err, "SIM_BIND_CHALLENGE_INVALID") {
		t.Fatalf("bad token err = %v, want SIM_BIND_CHALLENGE_INVALID", err)
	}
	updates, err := r.onAccountConfirmSimBindOutbound(ctx, &tg.AccountConfirmSimBindOutboundRequest{Token: challenge.Token})
	if err != nil {
		t.Fatalf("confirmSimBindOutbound: %v", err)
	}
	if !simBindUpdatesBound(updates) {
		t.Fatalf("confirmSimBindOutbound updates = %#v, want bound", updates)
	}
}

// getSettings returns defaults and setSelectedTab/setExpandedView persist them.
func TestLayer237FeedSettingsRoundTrip(t *testing.T) {
	r := New(Config{}, Deps{Feed: memory.NewFeedStore()}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 42)

	settings, err := r.onFeedGetSettings(ctx, &tg.FeedGetSettingsRequest{})
	if err != nil {
		t.Fatalf("getSettings: %v", err)
	}
	if settings.FilterIDs == nil {
		t.Fatal("getSettings FilterIDs is nil, want an empty vector")
	}

	updated, err := r.onFeedSetSelectedTab(ctx, &tg.FeedSetSelectedTabRequest{OpenAdded: true})
	if err != nil {
		t.Fatalf("setSelectedTab: %v", err)
	}
	if !updated.GetOpenAdded() {
		t.Fatalf("setSelectedTab result = %#v, want open_added", updated)
	}

	expanded, err := r.onFeedSetExpandedView(ctx, &tg.FeedSetExpandedViewRequest{ExpandedView: true})
	if err != nil {
		t.Fatalf("setExpandedView: %v", err)
	}
	if !expanded.GetExpandedView() || !expanded.GetOpenAdded() {
		t.Fatalf("setExpandedView result = %#v, want expanded_view and open_added", expanded)
	}

	forYouReq := &tg.FeedSetForYouSettingsRequest{}
	forYouReq.SetTranslateToLang("en")
	forYou, err := r.onFeedSetForYouSettings(ctx, forYouReq)
	if err != nil {
		t.Fatalf("setForYouSettings: %v", err)
	}
	if value, ok := forYou.GetForYouTranslateToLang(); !ok || value != "en" {
		t.Fatalf("setForYouSettings result = %#v", forYou)
	}
}

// feed.getSettings serves the same canonical, bounded filter_ids shape getFeed
// accepts, even for a row written directly with unsorted/negative/oversized ids.
func TestLayer237GetSettingsCanonicalizesStoredFilters(t *testing.T) {
	feed := memory.NewFeedStore()
	r := New(Config{}, Deps{Feed: feed, NewsFeed: domain.NewsFeedEnabled}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 42)
	raw := []int{5, -1, 2, 5, 1 << 31}
	for i := 0; i < domain.MaxFeedSourceFolders; i++ {
		raw = append(raw, 100+i)
	}
	if err := feed.SetFeedSources(ctx, 42, raw, false); err != nil {
		t.Fatalf("SetFeedSources: %v", err)
	}
	settings, err := r.onFeedGetSettings(ctx, &tg.FeedGetSettingsRequest{})
	if err != nil {
		t.Fatalf("getSettings: %v", err)
	}
	ids := settings.GetFilterIDs()
	if len(ids) > domain.MaxFeedSourceFolders {
		t.Fatalf("filter_ids = %v, want at most %d", ids, domain.MaxFeedSourceFolders)
	}
	for i, id := range ids {
		if id < 0 {
			t.Fatalf("filter_ids = %v, want no negatives", ids)
		}
		if id >= 1<<31 {
			t.Fatalf("filter_ids = %v, want no out-of-int32 ids", ids)
		}
		if i > 0 && ids[i-1] >= id {
			t.Fatalf("filter_ids = %v, want sorted and de-duplicated", ids)
		}
	}
}

// getHiddenChannels reflects the persisted hidden set and honors limit/offset.
func TestLayer237FeedHiddenChannels(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.viewer.ID, "", "Hidden One")
	peer := domain.Peer{Type: domain.PeerTypeChannel, ID: channel.ID}
	if err := f.feed.SetFeedHiddenChannel(f.ctx, f.viewer.ID, peer, 10); err != nil {
		t.Fatalf("SetFeedHiddenChannel: %v", err)
	}
	result, err := f.router.onFeedGetHiddenChannels(f.viewerCtx(), &tg.FeedGetHiddenChannelsRequest{Limit: 20})
	if err != nil {
		t.Fatalf("getHiddenChannels: %v", err)
	}
	if result.Count != 1 || len(result.Items) != 1 || result.Items[0].HiddenAt != 10 {
		t.Fatalf("hidden channels = %#v", result)
	}
}

// getHiddenChannels omits entries whose channel no longer resolves to a readable
// channel, so Count/Items match the chats vector.
func TestLayer237FeedHiddenChannelsSkipsUnresolvable(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.viewer.ID, "", "Hidden Resolvable")
	resolvable := domain.Peer{Type: domain.PeerTypeChannel, ID: channel.ID}
	unknown := domain.Peer{Type: domain.PeerTypeChannel, ID: 999999}
	if err := f.feed.SetFeedHiddenChannel(f.ctx, f.viewer.ID, unknown, 5); err != nil {
		t.Fatalf("SetFeedHiddenChannel(unknown): %v", err)
	}
	if err := f.feed.SetFeedHiddenChannel(f.ctx, f.viewer.ID, resolvable, 10); err != nil {
		t.Fatalf("SetFeedHiddenChannel(resolvable): %v", err)
	}
	result, err := f.router.onFeedGetHiddenChannels(f.viewerCtx(), &tg.FeedGetHiddenChannelsRequest{Limit: 20})
	if err != nil {
		t.Fatalf("getHiddenChannels: %v", err)
	}
	// The readable set drives count, items and chats, so a stale unreadable entry
	// is neither counted nor served.
	if result.Count != 1 || len(result.Items) != 1 || len(result.Chats) != 1 {
		t.Fatalf("hidden channels = %#v, want only the resolvable one", result)
	}
}

// getHiddenChannels paginates with a stable cursor over the stored rows, so paging
// through yields every hidden channel exactly once.
func TestLayer237GetHiddenChannelsPaginatesStably(t *testing.T) {
	f := newFeedFixture(t)
	titles := []string{"Hidden Page A", "Hidden Page B", "Hidden Page C"}
	for i, title := range titles {
		channel := f.broadcast(f.viewer.ID, "", title)
		if err := f.feed.SetFeedHiddenChannel(f.ctx, f.viewer.ID, domain.Peer{Type: domain.PeerTypeChannel, ID: channel.ID}, 10+i); err != nil {
			t.Fatalf("SetFeedHiddenChannel: %v", err)
		}
	}
	seen := make(map[int64]struct{})
	offset := ""
	for page := 0; page < 5; page++ {
		req := &tg.FeedGetHiddenChannelsRequest{Limit: 2}
		if offset != "" {
			req.Offset = offset
		}
		res, err := f.router.onFeedGetHiddenChannels(f.viewerCtx(), req)
		if err != nil {
			t.Fatalf("getHiddenChannels: %v", err)
		}
		if res.Count != 3 {
			t.Fatalf("count = %d, want 3", res.Count)
		}
		for _, item := range res.Items {
			if peer, ok := item.Peer.(*tg.PeerChannel); ok {
				seen[peer.ChannelID] = struct{}{}
			}
		}
		offset = res.NextOffset
		if offset == "" {
			break
		}
	}
	if len(seen) != 3 {
		t.Fatalf("paged hidden channels = %d distinct, want 3", len(seen))
	}
}

// A stale hidden row (kept across a leave/ban) must not consume the cap or block a
// new hide it cannot be listed to remove.
func TestLayer237SetChannelHiddenPrunesStaleAtCap(t *testing.T) {
	f := newFeedFixture(t)
	for i := 0; i < domain.MaxFeedChannels; i++ {
		peer := domain.Peer{Type: domain.PeerTypeChannel, ID: int64(900000 + i)}
		if err := f.feed.SetFeedHiddenChannel(f.ctx, f.viewer.ID, peer, 1); err != nil {
			t.Fatalf("seed hidden %d: %v", i, err)
		}
	}
	channel := f.broadcast(f.viewer.ID, "", "Hide At Cap")
	input := &tg.InputChannel{ChannelID: channel.ID, AccessHash: channel.AccessHash}
	if _, err := f.router.onFeedSetChannelHidden(f.viewerCtx(), &tg.FeedSetChannelHiddenRequest{Channel: input, Hidden: true}); err != nil {
		t.Fatalf("hide at cap with stale rows: %v", err)
	}
	entries, _ := f.feed.ListFeedHiddenChannels(f.ctx, f.viewer.ID, domain.MaxFeedChannels+1)
	found := false
	for _, entry := range entries {
		if entry.Peer.ID == channel.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("new channel was not hidden after pruning stale rows")
	}
}

// A hide below the cap does not resolve the hidden set, so it succeeds even when
// the channel store is unavailable for the batch read.
func TestLayer237SetChannelHiddenBelowCapSkipsResolution(t *testing.T) {
	f := newFeedFixture(t)
	if err := f.feed.SetFeedHiddenChannel(f.ctx, f.viewer.ID, domain.Peer{Type: domain.PeerTypeUser, ID: 5}, 5); err != nil {
		t.Fatalf("seed: %v", err)
	}
	f.router.deps.Channels = failGetChannels{Service: f.channels()}
	channel := f.broadcast(f.viewer.ID, "", "Below Cap")
	input := &tg.InputChannel{ChannelID: channel.ID, AccessHash: channel.AccessHash}
	if _, err := f.router.onFeedSetChannelHidden(f.viewerCtx(), &tg.FeedSetChannelHiddenRequest{Channel: input, Hidden: true}); err != nil {
		t.Fatalf("hide below cap with a failing channel store: %v", err)
	}
}

// A non-channel hidden row at the cap is pruned (never counted as readable), so it
// cannot block a hide the client cannot otherwise remove.
func TestLayer237SetChannelHiddenPrunesNonChannelAtCap(t *testing.T) {
	f := newFeedFixture(t)
	for i := 0; i < domain.MaxFeedChannels; i++ {
		peer := domain.Peer{Type: domain.PeerTypeUser, ID: int64(900000 + i)}
		if err := f.feed.SetFeedHiddenChannel(f.ctx, f.viewer.ID, peer, 1); err != nil {
			t.Fatalf("seed non-channel %d: %v", i, err)
		}
	}
	channel := f.broadcast(f.viewer.ID, "", "Hide At Cap NonChannel")
	input := &tg.InputChannel{ChannelID: channel.ID, AccessHash: channel.AccessHash}
	if _, err := f.router.onFeedSetChannelHidden(f.viewerCtx(), &tg.FeedSetChannelHiddenRequest{Channel: input, Hidden: true}); err != nil {
		t.Fatalf("hide at cap with non-channel rows: %v", err)
	}
}

// The Added-tab response hash excludes the stored regular source selection, so a
// change to it from another session does not invalidate a cached Added page.
func TestLayer237FeedHashSettingsDropsRegularSelectionOnAdded(t *testing.T) {
	settings := store.FeedSettings{OpenAdded: true, FilterIDs: []int{0, 2}, ExcludeArchive: true}
	got := feedHashSettings(settings, true)
	if got.FilterIDs != nil || got.ExcludeArchive {
		t.Fatalf("feedHashSettings(added) = %#v, want filter_ids/exclude_archive cleared", got)
	}
	if !got.OpenAdded {
		t.Fatalf("feedHashSettings(added) = %#v, want open_added retained", got)
	}
	if plain := feedHashSettings(settings, false); plain.FilterIDs == nil || !plain.ExcludeArchive {
		t.Fatalf("feedHashSettings(regular) = %#v, want the selection retained", plain)
	}
}

// On the Added tab the response settings do not carry the stored regular source
// selection, so the returned body matches the hash.
func TestLayer237FeedAddedTabSettingsExcludeRegularSelection(t *testing.T) {
	f := newFeedFixture(t)
	news := f.broadcast(f.viewer.ID, "", "Added Settings News")
	if err := f.feed.AddFeedNewsChannel(f.ctx, f.viewer.ID, news.ID, 1700000000); err != nil {
		t.Fatalf("AddFeedNewsChannel: %v", err)
	}
	if err := f.feed.SetFeedSources(f.ctx, f.viewer.ID, []int{0, 2}, true); err != nil {
		t.Fatalf("SetFeedSources: %v", err)
	}
	ctx := WithLayer(f.viewerCtx(), 237)
	if _, err := f.router.onFeedSetSelectedTab(ctx, &tg.FeedSetSelectedTabRequest{OpenAdded: true}); err != nil {
		t.Fatalf("setSelectedTab: %v", err)
	}
	page, err := f.router.onFeedGetFeed(ctx, &tg.FeedGetFeedRequest{Limit: 10})
	if err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	settings := page.(*tg.FeedFeedMessages).Settings
	if ids := settings.GetFilterIDs(); len(ids) != 0 {
		t.Fatalf("Added-tab filter_ids = %v, want empty", ids)
	}
	if settings.GetExcludeArchive() {
		t.Fatal("Added-tab exclude_archive = true, want false")
	}
}

// A stale News row (kept when a leave/kick cleanup was skipped) must not consume
// the cap or block a new for_news join it cannot be served by.
func TestLayer237ForNewsPrunesStaleAtCap(t *testing.T) {
	f := newFeedFixture(t)
	for i := 0; i < domain.MaxFeedChannels; i++ {
		if err := f.feed.AddFeedNewsChannel(f.ctx, f.viewer.ID, int64(900000+i), 1); err != nil {
			t.Fatalf("seed news %d: %v", i, err)
		}
	}
	channel := f.broadcast(f.viewer.ID, "", "News At Cap")
	input := &tg.InputChannel{ChannelID: channel.ID, AccessHash: channel.AccessHash}
	if _, err := f.router.onChannelsJoinChannelForNews(f.viewerCtx(), input); err != nil {
		t.Fatalf("for_news join at cap with stale rows: %v", err)
	}
	if added, _ := f.feed.IsFeedNewsChannel(f.ctx, f.viewer.ID, channel.ID); !added {
		t.Fatal("new channel not added to News after pruning stale rows")
	}
}

// failGetChannels fails GetChannels so the capacity check's store-failure mode can
// be exercised.
type failGetChannels struct{ *appchannels.Service }

func (failGetChannels) GetChannels(context.Context, int64, []int64) ([]domain.ChannelView, error) {
	return nil, errors.New("channel store down")
}

// A channel-store failure during the News capacity check surfaces as INTERNAL, not
// LIMIT_INVALID (the list is not genuinely full).
func TestLayer237ForNewsCapacityStoreFailureIsInternal(t *testing.T) {
	f := newFeedFixture(t)
	for i := 0; i < domain.MaxFeedChannels; i++ {
		if err := f.feed.AddFeedNewsChannel(f.ctx, f.viewer.ID, int64(900000+i), 1); err != nil {
			t.Fatalf("seed news %d: %v", i, err)
		}
	}
	f.router.deps.Channels = failGetChannels{Service: f.channels()}
	channel := f.broadcast(f.viewer.ID, "", "cap store")
	input := &tg.InputChannel{ChannelID: channel.ID, AccessHash: channel.AccessHash}
	if _, err := f.router.onChannelsJoinChannelForNews(f.viewerCtx(), input); err == nil || tgerr.Is(err, "LIMIT_INVALID") {
		t.Fatalf("err = %v, want an internal error (not LIMIT_INVALID)", err)
	}
}

// A hidden row of a non-channel peer type is not counted or served, even if its id
// collides with a readable channel.
func TestLayer237GetHiddenChannelsIgnoresNonChannelPeers(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.viewer.ID, "", "Collide")
	if err := f.feed.SetFeedHiddenChannel(f.ctx, f.viewer.ID, domain.Peer{Type: domain.PeerTypeUser, ID: channel.ID}, 10); err != nil {
		t.Fatalf("SetFeedHiddenChannel: %v", err)
	}
	result, err := f.router.onFeedGetHiddenChannels(f.viewerCtx(), &tg.FeedGetHiddenChannelsRequest{Limit: 20})
	if err != nil {
		t.Fatalf("getHiddenChannels: %v", err)
	}
	if result.Count != 0 || len(result.Items) != 0 || len(result.Chats) != 0 {
		t.Fatalf("hidden channels = %#v, want the non-channel row ignored", result)
	}
}

// setChannelHidden rejects a channel the caller cannot read, so a crafted or
// guessed id cannot be stored in the hidden set.
func TestLayer237SetChannelHiddenRejectsUnreadable(t *testing.T) {
	f := newFeedFixture(t)
	private := f.broadcast(f.owner.ID, "", "Private Hidden")
	input := &tg.InputChannel{ChannelID: private.ID, AccessHash: private.AccessHash}
	if _, err := f.router.onFeedSetChannelHidden(f.viewerCtx(), &tg.FeedSetChannelHiddenRequest{Channel: input, Hidden: true}); err == nil {
		t.Fatal("hid a channel the viewer cannot read")
	}
	if entries, _ := f.feed.ListFeedHiddenChannels(f.ctx, f.viewer.ID, 10); len(entries) != 0 {
		t.Fatalf("hidden entries = %d, want 0", len(entries))
	}
}

// setChannelHidden persists a readable channel.
func TestLayer237SetChannelHiddenPersists(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.viewer.ID, "", "Visible Hidden")
	input := &tg.InputChannel{ChannelID: channel.ID, AccessHash: channel.AccessHash}
	if _, err := f.router.onFeedSetChannelHidden(f.viewerCtx(), &tg.FeedSetChannelHiddenRequest{Channel: input, Hidden: true}); err != nil {
		t.Fatalf("setChannelHidden: %v", err)
	}
	if added, _ := f.feed.ListFeedHiddenChannels(f.ctx, f.viewer.ID, 10); len(added) != 1 || added[0].Peer.ID != channel.ID {
		t.Fatalf("hidden entries = %+v, want the channel", added)
	}
}

// feed.translatePosts translates caller-supplied text through the shared
// translation service.
func TestLayer237FeedTranslatePostsText(t *testing.T) {
	svc := &captureTranslationService{}
	r := New(Config{}, Deps{Translation: svc}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 42)
	req := &tg.FeedTranslatePostsRequest{
		ToLang: "en",
		Posts:  []tg.InputFeedPostClass{&tg.InputFeedPostText{Text: tg.TextWithEntities{Text: "hola"}}},
	}
	result, err := r.onFeedTranslatePosts(ctx, req)
	if err != nil {
		t.Fatalf("translatePosts: %v", err)
	}
	if len(result.Result) != 1 || result.Result[0].Text != "translated:hola" {
		t.Fatalf("translatePosts result = %#v", result.Result)
	}
}

// feed.translatePosts rejects invalid-UTF-8 to_lang like setForYouSettings.
func TestLayer237FeedTranslatePostsInvalidLang(t *testing.T) {
	svc := &captureTranslationService{}
	r := New(Config{}, Deps{Translation: svc}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 42)
	req := &tg.FeedTranslatePostsRequest{
		ToLang: "\xff\xfe",
		Posts:  []tg.InputFeedPostClass{&tg.InputFeedPostText{Text: tg.TextWithEntities{Text: "hola"}}},
	}
	if _, err := r.onFeedTranslatePosts(ctx, req); err == nil {
		t.Fatal("translatePosts accepted an invalid-UTF-8 to_lang")
	}
}

// feed.getFeed serves the News "Added" feed only when the Added tab is selected
// (feed.setSelectedTab(open_added)); it is restricted to the added channels.
func TestLayer237FeedUsesAddedNewsChannels(t *testing.T) {
	f := newFeedFixture(t)
	added := f.broadcast(f.viewer.ID, "", "Added News")
	other := f.broadcast(f.viewer.ID, "", "Other Channel")
	f.post(added.ID, f.viewer.ID, 1, "in news", 1700000100)
	f.post(other.ID, f.viewer.ID, 2, "not in news", 1700000200)
	if err := f.feed.AddFeedNewsChannel(f.ctx, f.viewer.ID, added.ID, 1700000000); err != nil {
		t.Fatalf("AddFeedNewsChannel: %v", err)
	}
	ctx := WithLayer(f.viewerCtx(), 237)
	if _, err := f.router.onFeedSetSelectedTab(ctx, &tg.FeedSetSelectedTabRequest{OpenAdded: true}); err != nil {
		t.Fatalf("setSelectedTab: %v", err)
	}
	page, err := f.router.onFeedGetFeed(ctx, &tg.FeedGetFeedRequest{Limit: 10})
	if err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	messages := page.(*tg.FeedFeedMessages).Messages
	if len(messages) != 1 || messages[0].(*tg.Message).Message != "in news" {
		t.Fatalf("Added feed = %#v, want only the added channel's post", messages)
	}
}

// A pre-237 session on an account whose other session selected the Added tab is
// still served the regular feed (the Added surface is Layer 237).
func TestLayer237FeedAddedRequiresLayer237(t *testing.T) {
	f := newFeedFixture(t)
	added := f.broadcast(f.viewer.ID, "", "Added News")
	other := f.broadcast(f.viewer.ID, "", "Other Channel")
	f.post(added.ID, f.viewer.ID, 1, "in news", 1700000100)
	f.post(other.ID, f.viewer.ID, 2, "not in news", 1700000200)
	if err := f.feed.AddFeedNewsChannel(f.ctx, f.viewer.ID, added.ID, 1700000000); err != nil {
		t.Fatalf("AddFeedNewsChannel: %v", err)
	}
	if _, err := f.router.onFeedSetSelectedTab(WithLayer(f.viewerCtx(), 237), &tg.FeedSetSelectedTabRequest{OpenAdded: true}); err != nil {
		t.Fatalf("setSelectedTab: %v", err)
	}
	page, err := f.router.onFeedGetFeed(WithLayer(f.viewerCtx(), 236), &tg.FeedGetFeedRequest{Limit: 10})
	if err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	seen := map[string]bool{}
	for _, message := range page.(*tg.FeedFeedMessages).Messages {
		seen[message.(*tg.Message).Message] = true
	}
	if !seen["in news"] || !seen["not in news"] {
		t.Fatalf("pre-237 feed = %v, want the regular feed", seen)
	}
}

// Adding a channel to News must not collapse the regular feed while the Added
// tab is not selected: with open_added=false the feed still includes the other
// joined channels.
func TestLayer237FeedNotCollapsedByNewsChannels(t *testing.T) {
	f := newFeedFixture(t)
	added := f.broadcast(f.viewer.ID, "", "Added News")
	other := f.broadcast(f.viewer.ID, "", "Other Channel")
	f.post(added.ID, f.viewer.ID, 1, "in news", 1700000100)
	f.post(other.ID, f.viewer.ID, 2, "not in news", 1700000200)
	if err := f.feed.AddFeedNewsChannel(f.ctx, f.viewer.ID, added.ID, 1700000000); err != nil {
		t.Fatalf("AddFeedNewsChannel: %v", err)
	}
	page, err := f.router.onFeedGetFeed(f.viewerCtx(), &tg.FeedGetFeedRequest{Limit: 10})
	if err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	seen := map[string]bool{}
	for _, message := range page.(*tg.FeedFeedMessages).Messages {
		seen[message.(*tg.Message).Message] = true
	}
	if !seen["in news"] || !seen["not in news"] {
		t.Fatalf("regular feed = %v, want both channels' posts", seen)
	}
}

// A disabled News feed answers ACCESS_DENIED for feed.* at the protocol boundary.
func TestLayer237NewsFeedDisabledGate(t *testing.T) {
	r := New(Config{}, Deps{NewsFeed: domain.NewsFeedDisabled, Feed: memory.NewFeedStore()}, zaptest.NewLogger(t), clock.System)
	key := [8]byte{3}
	ctx := WithAuthKeyID(WithUserID(context.Background(), 7), key)
	body := encodeExactLayerRPC(t, tlprofile.ProfileCanonical, &tg.FeedGetFeedRequest{Limit: 20})
	admitted, err := r.AdmitLayer(tlprofile.ProfileCanonical, &body, tlprofile.Limits{})
	if err != nil {
		t.Fatalf("admit canonical feed.getFeed: %v", err)
	}
	if _, _, err := r.DispatchAdmitted(ctx, key, 1, 0, 1, admitted); !tgerr.Is(err, "ACCESS_DENIED") {
		t.Fatalf("disabled getFeed err = %v, want ACCESS_DENIED", err)
	}
}

// messages.reportFeedEvents is not a feed.* method, so the News-feed gate does not
// apply to it (an empty request reaches the handler's own validation).
func TestLayer237ReportFeedEventsNotGated(t *testing.T) {
	r := New(Config{}, Deps{NewsFeed: domain.NewsFeedDisabled, Feed: memory.NewFeedStore()}, zaptest.NewLogger(t), clock.System)
	key := [8]byte{3}
	ctx := WithAuthKeyID(WithUserID(context.Background(), 7), key)
	body := encodeExactLayerRPC(t, tlprofile.ProfileCanonical, &tg.MessagesReportFeedEventsRequest{})
	admitted, err := r.AdmitLayer(tlprofile.ProfileCanonical, &body, tlprofile.Limits{})
	if err != nil {
		t.Fatalf("admit canonical reportFeedEvents: %v", err)
	}
	_, _, err = r.DispatchAdmitted(ctx, key, 1, 0, 1, admitted)
	if tgerr.Is(err, "ACCESS_DENIED") || tgerr.Is(err, "PREMIUM_ACCOUNT_REQUIRED") {
		t.Fatalf("reportFeedEvents gated with News disabled: %v", err)
	}
}

// A premium-only News feed requires an active subscription.
func TestLayer237NewsFeedPremiumGate(t *testing.T) {
	ctx := context.Background()
	userStore := memory.NewUserStore()
	free, err := userStore.Create(ctx, domain.User{AccessHash: 1, Phone: "15550030001", FirstName: "Free"})
	if err != nil {
		t.Fatalf("create free user: %v", err)
	}
	premium, err := userStore.Create(ctx, domain.User{
		AccessHash:   2,
		Phone:        "15550030002",
		FirstName:    "Premium",
		PremiumUntil: int(time.Now().Add(24 * time.Hour).Unix()),
	})
	if err != nil {
		t.Fatalf("create premium user: %v", err)
	}
	r := New(Config{}, Deps{NewsFeed: domain.NewsFeedPremium, Users: appusers.NewService(userStore)}, zaptest.NewLogger(t), clock.System)
	if err := r.gateNewsFeed(WithUserID(ctx, free.ID)); !tgerr.Is(err, "PREMIUM_ACCOUNT_REQUIRED") {
		t.Fatalf("free user gate = %v, want PREMIUM_ACCOUNT_REQUIRED", err)
	}
	if err := r.gateNewsFeed(WithUserID(ctx, premium.ID)); err != nil {
		t.Fatalf("premium user gate = %v, want nil", err)
	}
}

// The session that completes the bind is recorded so authorization.sim_bind_primary
// is projected onto it (and only it).
func TestLayer237SimBindPrimaryAuthKeyRecorded(t *testing.T) {
	service := simbindapp.New(simbindapp.Config{Store: memory.NewSIMBindStore(), Code: "12345", Clock: clock.System.Now, ProjectPrimary: true})
	r := New(Config{}, Deps{SIMBind: service}, zaptest.NewLogger(t), clock.System)
	authKeyID := [8]byte{0xAB}
	ctx := WithAuthKeyID(WithUserID(context.Background(), 7), authKeyID)

	sent, err := r.onAccountRequestSimBind(ctx, &tg.AccountRequestSimBindRequest{})
	if err != nil {
		t.Fatalf("requestSimBind: %v", err)
	}
	code := sent.(*tg.AuthSentCode)
	if _, err := r.onAccountConfirmSimBind(ctx, &tg.AccountConfirmSimBindRequest{PhoneCodeHash: code.PhoneCodeHash, PhoneCode: "12345"}); err != nil {
		t.Fatalf("confirmSimBind: %v", err)
	}
	if got := r.simBindPrimaryAuthKey(ctx, 7); got != "ab00000000000000" {
		t.Fatalf("simBindPrimaryAuthKey = %q, want ab00000000000000", got)
	}
	// A reported SIM change marks the binding weak, so the projection is dropped.
	weakReq := &tg.AccountReportSimStateRequest{}
	weakReq.SetSimPresent(true)
	weakReq.SetSimChanged(true)
	if _, err := r.onAccountReportSimState(ctx, weakReq); err != nil {
		t.Fatalf("reportSimState(changed): %v", err)
	}
	if got := r.simBindPrimaryAuthKey(ctx, 7); got != "" {
		t.Fatalf("simBindPrimaryAuthKey after weak = %q, want empty", got)
	}
	// A fresh verified bind clears weak and restores the projection.
	sent2, err := r.onAccountRequestSimBind(ctx, &tg.AccountRequestSimBindRequest{})
	if err != nil {
		t.Fatalf("re-requestSimBind: %v", err)
	}
	code2 := sent2.(*tg.AuthSentCode)
	if _, err := r.onAccountConfirmSimBind(ctx, &tg.AccountConfirmSimBindRequest{PhoneCodeHash: code2.PhoneCodeHash, PhoneCode: "12345"}); err != nil {
		t.Fatalf("re-confirmSimBind: %v", err)
	}
	if got := r.simBindPrimaryAuthKey(ctx, 7); got != "ab00000000000000" {
		t.Fatalf("simBindPrimaryAuthKey after rebind = %q, want restored", got)
	}
}

// Without the ProjectPrimary opt-in a stored primary bind is never projected, so
// turning TELESRV_SIM_BIND_PROJECT_PRIMARY off stops the flag immediately.
func TestLayer237SimBindPrimaryHiddenWithoutOptIn(t *testing.T) {
	ctx := context.Background()
	store := memory.NewSIMBindStore()
	if err := store.SetSIMBindState(ctx, domain.SIMBindState{UserID: 7, Bound: true, Primary: true, PrimaryAuthKey: "ab00000000000000"}); err != nil {
		t.Fatalf("SetSIMBindState: %v", err)
	}
	service := simbindapp.New(simbindapp.Config{Store: store, Code: "12345", Clock: clock.System.Now}) // no ProjectPrimary
	r := New(Config{}, Deps{SIMBind: service}, zaptest.NewLogger(t), clock.System)
	if got := r.simBindPrimaryAuthKey(ctx, 7); got != "" {
		t.Fatalf("simBindPrimaryAuthKey with opt-in off = %q, want empty", got)
	}
}

// A getFeed request cannot name an unbounded number of source folders (each would
// cost a dialog query).
func TestLayer237FeedSourceFoldersBounded(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.viewer.ID, "", "Source Bounded")
	f.post(channel.ID, f.viewer.ID, 1, "one", 1700000100)
	req := &tg.FeedGetFeedRequest{Limit: 10}
	ids := make([]int, 0, domain.MaxFeedSourceFolders+1)
	for i := 1; i <= domain.MaxFeedSourceFolders+1; i++ {
		ids = append(ids, i)
	}
	source := tg.FeedSourcesSettings{}
	source.SetFilterIDs(ids)
	req.SetSettings(source)
	if _, err := f.router.onFeedGetFeed(f.viewerCtx(), req); !tgerr.Is(err, "LIMIT_INVALID") {
		t.Fatalf("too many source folders err = %v, want LIMIT_INVALID", err)
	}
}

// On the Added tab the regular source selection is unused, so an oversized
// filter_ids must not fail the request.
func TestLayer237FeedAddedTabIgnoresSourceValidation(t *testing.T) {
	f := newFeedFixture(t)
	news := f.broadcast(f.viewer.ID, "", "Added Ignore")
	if err := f.feed.AddFeedNewsChannel(f.ctx, f.viewer.ID, news.ID, 1); err != nil {
		t.Fatalf("AddFeedNewsChannel: %v", err)
	}
	ctx := WithLayer(f.viewerCtx(), 237)
	if _, err := f.router.onFeedSetSelectedTab(ctx, &tg.FeedSetSelectedTabRequest{OpenAdded: true}); err != nil {
		t.Fatalf("setSelectedTab: %v", err)
	}
	req := &tg.FeedGetFeedRequest{Limit: 10}
	ids := make([]int, 0, domain.MaxFeedSourceFolders+1)
	for i := 1; i <= domain.MaxFeedSourceFolders+1; i++ {
		ids = append(ids, i)
	}
	source := tg.FeedSourcesSettings{}
	source.SetFilterIDs(ids)
	req.SetSettings(source)
	if _, err := f.router.onFeedGetFeed(ctx, req); err != nil {
		t.Fatalf("Added-tab getFeed with oversized filter_ids errored: %v", err)
	}
}

// The first getFeed of a non-default legacy folder adopts it as the stored
// selection, so feed.getSettings agrees with the echoed settings.
func TestLayer237FeedFirstReadPersistsLegacySelection(t *testing.T) {
	f := newFeedFixture(t)
	const folder = 2
	page, err := f.router.onFeedGetFeed(f.viewerCtx(), &tg.FeedGetFeedRequest{Limit: 10, FilterID: folder})
	if err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	if ids := page.(*tg.FeedFeedMessages).Settings.GetFilterIDs(); len(ids) != 1 || ids[0] != folder {
		t.Fatalf("echoed filter_ids = %v, want [%d]", ids, folder)
	}
	got, err := f.router.onFeedGetSettings(f.viewerCtx(), &tg.FeedGetSettingsRequest{})
	if err != nil {
		t.Fatalf("getSettings: %v", err)
	}
	if ids := got.GetFilterIDs(); len(ids) != 1 || ids[0] != folder {
		t.Fatalf("getSettings filter_ids = %v, want the persisted [%d]", ids, folder)
	}
}

// A pre-237 read of the default main folder does not adopt a stored selection, so a
// later 237 session's own filter_id is honoured instead of being pinned.
func TestLayer237FeedDefaultLegacyReadNotAdopted(t *testing.T) {
	f := newFeedFixture(t)
	if _, err := f.router.onFeedGetFeed(f.viewerCtx(), &tg.FeedGetFeedRequest{Limit: 10, FilterID: domain.DialogMainFolderID}); err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	got, err := f.router.onFeedGetSettings(f.viewerCtx(), &tg.FeedGetSettingsRequest{})
	if err != nil {
		t.Fatalf("getSettings: %v", err)
	}
	if ids := got.GetFilterIDs(); len(ids) != 0 {
		t.Fatalf("getSettings filter_ids = %v, want empty (default read not adopted)", ids)
	}
}

// A pre-237 session expresses its folder through the legacy filter_id; it is
// served that folder but does not overwrite a 237 session's stored multi-folder
// selection.
func TestLayer237FeedLegacyFilterIDNotPersistedForPre237(t *testing.T) {
	f := newFeedFixture(t)
	if err := f.feed.SetFeedSources(f.ctx, f.viewer.ID, []int{domain.DialogMainFolderID, 2}, false); err != nil {
		t.Fatalf("SetFeedSources: %v", err)
	}
	page, err := f.router.onFeedGetFeed(WithLayer(f.viewerCtx(), 236), &tg.FeedGetFeedRequest{Limit: 10, FilterID: domain.DialogMainFolderID})
	if err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	stored, found, err := f.feed.GetFeedSettings(f.ctx, f.viewer.ID)
	if err != nil || !found {
		t.Fatalf("GetFeedSettings found=%v err=%v", found, err)
	}
	if len(stored.FilterIDs) != 2 || stored.FilterIDs[1] != 2 {
		t.Fatalf("pre-237 refresh overwrote the stored selection: %v", stored.FilterIDs)
	}
	// The response echoes the effective (legacy) source that produced the page.
	if ids := page.(*tg.FeedFeedMessages).Settings.GetFilterIDs(); len(ids) != 1 || ids[0] != domain.DialogMainFolderID {
		t.Fatalf("pre-237 echoed filter_ids = %v, want the effective [%d]", ids, domain.DialogMainFolderID)
	}
}

// A 237+ session with no stored selection and no FeedSourcesSettings still picks
// its folder with the legacy filter_id, and that choice is not adopted (a 237
// session only stores a selection through FeedSourcesSettings), so a later call
// with a different filter_id is served that folder.
func TestLayer237Feed237NoStoredHonoursFilterID(t *testing.T) {
	f := newFeedFixture(t)
	page, err := f.router.onFeedGetFeed(WithLayer(f.viewerCtx(), 237), &tg.FeedGetFeedRequest{Limit: 10, FilterID: 2})
	if err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	if ids := page.(*tg.FeedFeedMessages).Settings.GetFilterIDs(); len(ids) != 1 || ids[0] != 2 {
		t.Fatalf("237 no-settings filter_ids = %v, want the legacy [2]", ids)
	}
	if _, found, err := f.feed.GetFeedSettings(f.ctx, f.viewer.ID); err != nil || found {
		t.Fatalf("237 legacy filter_id was adopted: found=%v err=%v", found, err)
	}
	page2, err := f.router.onFeedGetFeed(WithLayer(f.viewerCtx(), 237), &tg.FeedGetFeedRequest{Limit: 10, FilterID: domain.DialogMainFolderID})
	if err != nil {
		t.Fatalf("getFeed second: %v", err)
	}
	if ids := page2.(*tg.FeedFeedMessages).Settings.GetFilterIDs(); len(ids) != 1 || ids[0] != domain.DialogMainFolderID {
		t.Fatalf("237 second call filter_ids = %v, want the switched [%d]", ids, domain.DialogMainFolderID)
	}
}

// A 237+ session without FeedSourcesSettings keeps its stored selection.
func TestLayer237Feed237WithoutSettingsKeepsStored(t *testing.T) {
	f := newFeedFixture(t)
	if err := f.feed.SetFeedSources(f.ctx, f.viewer.ID, []int{domain.DialogMainFolderID, 2}, false); err != nil {
		t.Fatalf("SetFeedSources: %v", err)
	}
	page, err := f.router.onFeedGetFeed(WithLayer(f.viewerCtx(), 237), &tg.FeedGetFeedRequest{Limit: 10, FilterID: domain.DialogMainFolderID})
	if err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	if ids := page.(*tg.FeedFeedMessages).Settings.GetFilterIDs(); len(ids) != 2 || ids[1] != 2 {
		t.Fatalf("237 no-settings filter_ids = %v, want the stored [%d 2]", ids, domain.DialogMainFolderID)
	}
}

// An invalid-UTF-8 translate_to_lang is rejected like the do-not-translate list.
func TestLayer237SetForYouRejectsInvalidLang(t *testing.T) {
	r := New(Config{}, Deps{Feed: memory.NewFeedStore()}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 42)
	req := &tg.FeedSetForYouSettingsRequest{}
	req.SetTranslateToLang("\xff\xfe")
	if _, err := r.onFeedSetForYouSettings(ctx, req); !tgerr.Is(err, "LIMIT_INVALID") {
		t.Fatalf("invalid translate_to_lang err = %v, want LIMIT_INVALID", err)
	}
}

// The interest-category prompt counts against the For-You limit instead of
// pushing the page one item past it.
func TestLayer237ForYouPromptWithinLimit(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.owner.ID, "foryou_prompt_public", "ForYou Prompt")
	f.post(channel.ID, f.owner.ID, 1, "a", 1700000100)
	f.post(channel.ID, f.owner.ID, 2, "b", 1700000200)
	result, err := f.router.onFeedGetForYou(f.viewerCtx(), &tg.FeedGetForYouRequest{Limit: 2})
	if err != nil {
		t.Fatalf("getForYou: %v", err)
	}
	if len(result.Items) > 2 {
		t.Fatalf("getForYou items = %d, want <= 2", len(result.Items))
	}
	if _, ok := result.Items[0].(*tg.FeedItemInterestCategories); !ok {
		t.Fatalf("getForYou first item = %T, want the interest-categories prompt", result.Items[0])
	}
}

// Leaving a channel removes it from the viewer's News "Added" list.
func TestLayer237LeaveChannelRemovesFromNews(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.owner.ID, "news_leave_public", "News Leave")
	f.post(channel.ID, f.owner.ID, 1, "post", 1700000100)
	input := &tg.InputChannel{ChannelID: channel.ID, AccessHash: channel.AccessHash}
	if _, err := f.router.onChannelsJoinChannelForNews(f.viewerCtx(), input); err != nil {
		t.Fatalf("for_news join: %v", err)
	}
	if added, _ := f.feed.IsFeedNewsChannel(f.ctx, f.viewer.ID, channel.ID); !added {
		t.Fatal("news entry not recorded")
	}
	if _, err := f.router.onChannelsLeaveChannel(f.viewerCtx(), input); err != nil {
		t.Fatalf("leave: %v", err)
	}
	if added, _ := f.feed.IsFeedNewsChannel(f.ctx, f.viewer.ID, channel.ID); added {
		t.Fatal("news entry survived leave")
	}
}

// For-You skips channels hidden via feed.setChannelHidden.
func TestLayer237ForYouSkipsHiddenChannels(t *testing.T) {
	f := newFeedFixture(t)
	hidden := f.broadcast(f.owner.ID, "foryou_hidden_public", "ForYou Hidden")
	f.post(hidden.ID, f.owner.ID, 1, "hidden post", 1700000100)
	if err := f.feed.SetFeedHiddenChannel(f.ctx, f.viewer.ID, domain.Peer{Type: domain.PeerTypeChannel, ID: hidden.ID}, 10); err != nil {
		t.Fatalf("SetFeedHiddenChannel: %v", err)
	}
	result, err := f.router.onFeedGetForYou(f.viewerCtx(), &tg.FeedGetForYouRequest{Limit: 5})
	if err != nil {
		t.Fatalf("getForYou: %v", err)
	}
	for _, chat := range result.Chats {
		if channel, ok := chat.(*tg.Channel); ok && channel.ID == hidden.ID {
			t.Fatal("hidden channel surfaced in For-You chats")
		}
	}
	for _, item := range result.Items {
		if msg, ok := item.(*tg.FeedItemMessage); ok {
			if m, ok := msg.Message.(*tg.Message); ok && m.Message == "hidden post" {
				t.Fatal("hidden channel post surfaced in For-You")
			}
		}
	}
}

// For-You never returns more items than the requested limit, even with the prompt.
func TestLayer237ForYouCappedToLimit(t *testing.T) {
	f := newFeedFixture(t)
	for i := 0; i < 3; i++ {
		channel := f.broadcast(f.owner.ID, "", "ForYou Cap")
		f.post(channel.ID, f.owner.ID, int64(i+1), "post", 1700000100+i)
	}
	result, err := f.router.onFeedGetForYou(f.viewerCtx(), &tg.FeedGetForYouRequest{Limit: 2})
	if err != nil {
		t.Fatalf("getForYou: %v", err)
	}
	if len(result.Items) > 2 {
		t.Fatalf("getForYou items = %d, want <= 2", len(result.Items))
	}
}

// For-You narrows chats/users to the channels/senders the retained items
// reference, so the response never carries metadata for truncated content.
func TestLayer237ForYouChatsNarrowedToItems(t *testing.T) {
	f := newFeedFixture(t)
	usernames := []string{"foryou_narrow_a", "foryou_narrow_b", "foryou_narrow_c", "foryou_narrow_d", "foryou_narrow_e"}
	for i, username := range usernames {
		channel := f.broadcast(f.owner.ID, username, "ForYou Narrow")
		f.post(channel.ID, f.owner.ID, int64(i+1), "post", 1700000100+i)
	}
	result, err := f.router.onFeedGetForYou(f.viewerCtx(), &tg.FeedGetForYouRequest{Limit: 3})
	if err != nil {
		t.Fatalf("getForYou: %v", err)
	}
	if len(result.Items) > 3 {
		t.Fatalf("items = %d, want <= 3", len(result.Items))
	}
	// The prompt reserves a slot, so at most 2 channels are referenced.
	if len(result.Chats) > 2 {
		t.Fatalf("chats = %d, want <= the retained items' channels", len(result.Chats))
	}
}

// Leaving a channel keeps the viewer's hidden-from-feed preference: a
// leave/rejoin must not permanently reset it (read paths skip unreadable hidden
// channels, and the row is pruned when the channel itself is deleted).
func TestLayer237LeaveChannelKeepsHidden(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.owner.ID, "hidden_leave_public", "Hidden Leave")
	input := &tg.InputChannel{ChannelID: channel.ID, AccessHash: channel.AccessHash}
	if _, err := f.router.onChannelsJoinChannelForNews(f.viewerCtx(), input); err != nil {
		t.Fatalf("join: %v", err)
	}
	if err := f.feed.SetFeedHiddenChannel(f.ctx, f.viewer.ID, domain.Peer{Type: domain.PeerTypeChannel, ID: channel.ID}, 10); err != nil {
		t.Fatalf("SetFeedHiddenChannel: %v", err)
	}
	if _, err := f.router.onChannelsLeaveChannel(f.viewerCtx(), input); err != nil {
		t.Fatalf("leave: %v", err)
	}
	if entries, _ := f.feed.ListFeedHiddenChannels(f.ctx, f.viewer.ID, 10); len(entries) != 1 {
		t.Fatalf("hidden entry was lost on leave: %+v", entries)
	}
	// The News "Added" entry is still dropped (it tracks membership).
	if added, _ := f.feed.IsFeedNewsChannel(f.ctx, f.viewer.ID, channel.ID); added {
		t.Fatal("news entry survived leave")
	}
}

// The per-user News list is bounded: a new for_news join is rejected once full,
// while re-adding an existing channel is allowed.
func TestLayer237NewsListBounded(t *testing.T) {
	feed := memory.NewFeedStore()
	r := New(Config{}, Deps{Feed: feed}, zaptest.NewLogger(t), clock.System)
	ctx := context.Background()
	for i := 0; i < domain.MaxFeedChannels; i++ {
		if err := feed.AddFeedNewsChannel(ctx, 42, int64(i+1), 1); err != nil {
			t.Fatalf("add %d: %v", i, err)
		}
	}
	if err := r.ensureFeedNewsCapacity(ctx, 42, int64(domain.MaxFeedChannels+1)); !tgerr.Is(err, "LIMIT_INVALID") {
		t.Fatalf("ensureFeedNewsCapacity(full) = %v, want LIMIT_INVALID", err)
	}
	if err := r.ensureFeedNewsCapacity(ctx, 42, 1); err != nil {
		t.Fatalf("ensureFeedNewsCapacity(existing) = %v, want nil", err)
	}
}

// countingTranslation records how many provider calls a request makes.
type countingTranslation struct{ calls int }

func (c *countingTranslation) Translate(_ context.Context, req domain.TranslationRequest) (domain.TranslationResult, error) {
	c.calls++
	out := make([]domain.TranslationText, len(req.Texts))
	for i := range req.Texts {
		out[i].Text = "t:" + req.Texts[i].Text
	}
	return domain.TranslationResult{Texts: out}, nil
}

func (c *countingTranslation) SetPeerDisabled(context.Context, int64, domain.Peer, bool) (bool, error) {
	return false, nil
}

func (c *countingTranslation) PeerDisabled(context.Context, int64, domain.Peer) (bool, error) {
	return false, nil
}

// feed.translatePosts batches caller text into one provider call.
func TestLayer237FeedTranslatePostsBatchesText(t *testing.T) {
	svc := &countingTranslation{}
	r := New(Config{}, Deps{Translation: svc}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 42)
	req := &tg.FeedTranslatePostsRequest{
		ToLang: "en",
		Posts: []tg.InputFeedPostClass{
			&tg.InputFeedPostText{Text: tg.TextWithEntities{Text: "a"}},
			&tg.InputFeedPostText{Text: tg.TextWithEntities{Text: "b"}},
		},
	}
	result, err := r.onFeedTranslatePosts(ctx, req)
	if err != nil {
		t.Fatalf("translatePosts: %v", err)
	}
	if svc.calls != 1 {
		t.Fatalf("translate calls = %d, want 1", svc.calls)
	}
	if len(result.Result) != 2 || result.Result[0].Text != "t:a" || result.Result[1].Text != "t:b" {
		t.Fatalf("result = %#v", result.Result)
	}
}

// The store enforces the hidden-from-feed cap and signals an explicit over-cap
// error, so the RPC can surface LIMIT_INVALID and no row is silently truncated.
func TestLayer237HiddenCapEnforcedByStore(t *testing.T) {
	feed := memory.NewFeedStore()
	ctx := context.Background()
	for i := 0; i < domain.MaxFeedChannels+5; i++ {
		err := feed.SetFeedHiddenChannel(ctx, 42, domain.Peer{Type: domain.PeerTypeChannel, ID: int64(i + 1)}, i)
		if i < domain.MaxFeedChannels {
			if err != nil {
				t.Fatalf("set %d: %v", i, err)
			}
		} else if !errors.Is(err, store.ErrFeedCapExceeded) {
			t.Fatalf("set %d err = %v, want ErrFeedCapExceeded", i, err)
		}
	}
	entries, err := feed.ListFeedHiddenChannels(ctx, 42, domain.MaxFeedChannels+10)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(entries) != domain.MaxFeedChannels {
		t.Fatalf("hidden count = %d, want the cap %d", len(entries), domain.MaxFeedChannels)
	}
}

// The store enforces the News-list cap with an explicit over-cap error too.
func TestLayer237NewsCapEnforcedByStore(t *testing.T) {
	feed := memory.NewFeedStore()
	ctx := context.Background()
	for i := 0; i < domain.MaxFeedChannels+5; i++ {
		err := feed.AddFeedNewsChannel(ctx, 42, int64(i+1), i)
		if i < domain.MaxFeedChannels {
			if err != nil {
				t.Fatalf("add %d: %v", i, err)
			}
		} else if !errors.Is(err, store.ErrFeedCapExceeded) {
			t.Fatalf("add %d err = %v, want ErrFeedCapExceeded", i, err)
		}
	}
	entries, err := feed.ListFeedNewsChannels(ctx, 42, domain.MaxFeedChannels+10)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(entries) != domain.MaxFeedChannels {
		t.Fatalf("news count = %d, want the cap %d", len(entries), domain.MaxFeedChannels)
	}
}

// For-You falls back to the viewer's own channels when every recommended channel
// was hidden, instead of serving an empty page.
func TestLayer237ForYouFallsBackWhenAllRecommendedHidden(t *testing.T) {
	f := newFeedFixture(t)
	rec := f.broadcast(f.owner.ID, "foryou_allhidden_public", "ForYou Hidden")
	f.post(rec.ID, f.owner.ID, 1, "hidden rec", 1700000100)
	if err := f.feed.SetFeedHiddenChannel(f.ctx, f.viewer.ID, domain.Peer{Type: domain.PeerTypeChannel, ID: rec.ID}, 10); err != nil {
		t.Fatalf("SetFeedHiddenChannel: %v", err)
	}
	own := f.broadcast(f.viewer.ID, "", "Viewer Own")
	f.post(own.ID, f.viewer.ID, 2, "own post", 1700000200)
	result, err := f.router.onFeedGetForYou(f.viewerCtx(), &tg.FeedGetForYouRequest{Limit: 5})
	if err != nil {
		t.Fatalf("getForYou: %v", err)
	}
	found := false
	for _, item := range result.Items {
		if m, ok := item.(*tg.FeedItemMessage); ok {
			if msg, ok := m.Message.(*tg.Message); ok && msg.Message == "own post" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("For-You did not fall back to the viewer's own channels: %#v", result.Items)
	}
	for _, chat := range result.Chats {
		if channel, ok := chat.(*tg.Channel); ok && channel.ID == rec.ID {
			t.Fatal("hidden recommended channel surfaced in For-You")
		}
	}
}

// A translation of a message in a private channel the viewer cannot access answers
// PEER_ID_INVALID, not INTERNAL.
func TestLayer237TranslatePostsPrivateChannel(t *testing.T) {
	f := newFeedFixture(t)
	f.router.deps.Translation = &captureTranslationService{}
	priv := f.broadcast(f.owner.ID, "", "Private Translate")
	req := &tg.FeedTranslatePostsRequest{
		ToLang: "en",
		Posts: []tg.InputFeedPostClass{&tg.InputFeedPost{
			Peer:  &tg.InputPeerChannel{ChannelID: priv.ID, AccessHash: priv.AccessHash},
			MsgID: 1,
		}},
	}
	if _, err := f.router.onFeedTranslatePosts(f.viewerCtx(), req); !tgerr.Is(err, "PEER_ID_INVALID") {
		t.Fatalf("private channel translate err = %v, want PEER_ID_INVALID", err)
	}
}

// The response hash covers the chat channel ids.
func TestFeedResponseHashCoversChats(t *testing.T) {
	a := feedResponseHash(0, nil, feedPos{}, false, store.FeedSettings{}, nil, []int64{1, 2})
	b := feedResponseHash(0, nil, feedPos{}, false, store.FeedSettings{}, nil, []int64{1})
	if a == b {
		t.Fatal("feedResponseHash does not cover the chat channel ids")
	}
}

// The News "Added" tab and the regular feed keep independent read watermarks.
func TestLayer237ReadWatermarkIsTabAware(t *testing.T) {
	f := newFeedFixture(t)
	// The Added tab must be servable for its watermark key to apply: add a News
	// channel first.
	news := f.broadcast(f.viewer.ID, "", "Watermark News")
	if err := f.feed.AddFeedNewsChannel(f.ctx, f.viewer.ID, news.ID, 1700000000); err != nil {
		t.Fatalf("AddFeedNewsChannel: %v", err)
	}
	regularPos := tg.FeedPosition{Date: 1700000300, Peer: &tg.PeerChannel{ChannelID: 555}, ID: 7}
	ctx := WithLayer(f.viewerCtx(), 237)
	if _, err := f.router.onFeedReadFeed(ctx, &tg.FeedReadFeedRequest{FilterID: 0, MaxPosition: regularPos}); err != nil {
		t.Fatalf("readFeed regular: %v", err)
	}
	if _, err := f.router.onFeedSetSelectedTab(ctx, &tg.FeedSetSelectedTabRequest{OpenAdded: true}); err != nil {
		t.Fatalf("setSelectedTab: %v", err)
	}
	addedPos := tg.FeedPosition{Date: 1700000900, Peer: &tg.PeerChannel{ChannelID: 556}, ID: 9}
	if _, err := f.router.onFeedReadFeed(ctx, &tg.FeedReadFeedRequest{FilterID: 0, MaxPosition: addedPos}); err != nil {
		t.Fatalf("readFeed added: %v", err)
	}
	regular, found, err := f.feed.GetFeedReadState(f.ctx, f.viewer.ID, 0)
	if err != nil || !found || regular.MsgID != 7 {
		t.Fatalf("regular watermark = %+v found=%v err=%v, want msg 7", regular, found, err)
	}
	added, found, err := f.feed.GetFeedReadState(f.ctx, f.viewer.ID, feedWatermarkFilterID(0, true))
	if err != nil || !found || added.MsgID != 9 {
		t.Fatalf("added watermark = %+v found=%v err=%v, want msg 9", added, found, err)
	}
}

// feed.readFeed rejects a negative filter_id (matching getFeed) instead of
// writing an unreachable watermark key.
func TestLayer237ReadFeedRejectsNegativeFilterID(t *testing.T) {
	f := newFeedFixture(t)
	pos := tg.FeedPosition{Date: 1, Peer: &tg.PeerChannel{ChannelID: 5}, ID: 1}
	if _, err := f.router.onFeedReadFeed(f.viewerCtx(), &tg.FeedReadFeedRequest{FilterID: -1, MaxPosition: pos}); !tgerr.Is(err, "LIMIT_INVALID") {
		t.Fatalf("readFeed filter_id=-1 err = %v, want LIMIT_INVALID", err)
	}
}

// The Added tab's read marker is server-internal, so readFeed there does not emit
// an updateReadFeed that would advance the client's regular-feed read state.
func TestLayer237ReadFeedAddedSuppressesUpdate(t *testing.T) {
	f := newFeedFixture(t)
	news := f.broadcast(f.viewer.ID, "", "Suppress News")
	if err := f.feed.AddFeedNewsChannel(f.ctx, f.viewer.ID, news.ID, 1700000000); err != nil {
		t.Fatalf("AddFeedNewsChannel: %v", err)
	}
	ctx := WithLayer(f.viewerCtx(), 237)
	if _, err := f.router.onFeedSetSelectedTab(ctx, &tg.FeedSetSelectedTabRequest{OpenAdded: true}); err != nil {
		t.Fatalf("setSelectedTab: %v", err)
	}
	position := tg.FeedPosition{Date: 1700000900, Peer: &tg.PeerChannel{ChannelID: 556}, ID: 9}
	result, err := f.router.onFeedReadFeed(ctx, &tg.FeedReadFeedRequest{FilterID: 0, MaxPosition: position})
	if err != nil {
		t.Fatalf("readFeed added: %v", err)
	}
	updates, ok := result.(*tg.Updates)
	if !ok || len(updates.Updates) != 0 {
		t.Fatalf("readFeed on Added = %T %+v, want no updateReadFeed", result, result)
	}
	// The server still recorded the tab-internal marker for offset_to_max_read.
	if state, found, err := f.feed.GetFeedReadState(f.ctx, f.viewer.ID, feedWatermarkFilterID(0, true)); err != nil || !found || state.MsgID != 9 {
		t.Fatalf("added watermark = %+v found=%v err=%v, want msg 9", state, found, err)
	}
	// The regular feed's client-visible marker is untouched.
	if _, found, err := f.feed.GetFeedReadState(f.ctx, f.viewer.ID, 0); err != nil || found {
		t.Fatalf("regular watermark found=%v err=%v, want unset", found, err)
	}
}

// An invalid for_news request reports the channel error (the join resolves the
// channel first) and never mutates stored News state, even at the cap.
func TestLayer237ForNewsInvalidChannelNoCapMutation(t *testing.T) {
	f := newFeedFixture(t)
	for i := 0; i < domain.MaxFeedChannels; i++ {
		if err := f.feed.AddFeedNewsChannel(f.ctx, f.viewer.ID, int64(900000+i), 1); err != nil {
			t.Fatalf("seed news %d: %v", i, err)
		}
	}
	input := &tg.InputChannel{ChannelID: 987654321, AccessHash: 987654321}
	_, err := f.router.onChannelsJoinChannelForNews(f.viewerCtx(), input)
	if err == nil || tgerr.Is(err, "LIMIT_INVALID") {
		t.Fatalf("invalid-channel for_news err = %v, want a channel error", err)
	}
	entries, _ := f.feed.ListFeedNewsChannels(f.ctx, f.viewer.ID, domain.MaxFeedChannels+1)
	if len(entries) != domain.MaxFeedChannels {
		t.Fatalf("news rows = %d, want %d (unchanged)", len(entries), domain.MaxFeedChannels)
	}
}

// An invalid for_news request at the cap over resolvable rows reports the channel
// error, not LIMIT_INVALID, because the join validates first.
func TestLayer237ForNewsInvalidChannelReportsChannelErrorAtCap(t *testing.T) {
	f := newFeedFixture(t)
	for i := 0; i < domain.MaxFeedChannels; i++ {
		ch := f.broadcast(f.viewer.ID, "", "news cap")
		if err := f.feed.AddFeedNewsChannel(f.ctx, f.viewer.ID, ch.ID, 1); err != nil {
			t.Fatalf("seed news %d: %v", i, err)
		}
	}
	input := &tg.InputChannel{ChannelID: 987654321, AccessHash: 987654321}
	if _, err := f.router.onChannelsJoinChannelForNews(f.viewerCtx(), input); err == nil || tgerr.Is(err, "LIMIT_INVALID") {
		t.Fatalf("err = %v, want a channel error", err)
	}
}

// A stored source selection with more ids than the request path allows is
// re-canonicalized and truncated on read, so it cannot fan out unboundedly.
func TestLayer237FeedStoredSourcesBounded(t *testing.T) {
	f := newFeedFixture(t)
	ids := make([]int, 0, domain.MaxFeedSourceFolders+40)
	for i := 1; i <= domain.MaxFeedSourceFolders+40; i++ {
		ids = append(ids, i)
	}
	if err := f.feed.SetFeedSources(f.ctx, f.viewer.ID, ids, false); err != nil {
		t.Fatalf("SetFeedSources: %v", err)
	}
	page, err := f.router.onFeedGetFeed(f.viewerCtx(), &tg.FeedGetFeedRequest{Limit: 10})
	if err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	if got := page.(*tg.FeedFeedMessages).Settings.GetFilterIDs(); len(got) > domain.MaxFeedSourceFolders {
		t.Fatalf("echoed filter_ids = %d ids, want at most %d", len(got), domain.MaxFeedSourceFolders)
	}
}

// A FeedSourcesSettings selection is persisted and echoed, so feed.getSettings
// reports the source folders the viewer selected instead of always the defaults.
func TestLayer237FeedPersistsSources(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.viewer.ID, "", "Source Persist")
	f.post(channel.ID, f.viewer.ID, 1, "one", 1700000100)
	req := &tg.FeedGetFeedRequest{Limit: 10}
	source := tg.FeedSourcesSettings{}
	source.SetFilterIDs([]int{0, 2})
	source.SetExcludeArchive(true)
	req.SetSettings(source)
	page, err := f.router.onFeedGetFeed(f.viewerCtx(), req)
	if err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	settings := page.(*tg.FeedFeedMessages).Settings
	if ids := settings.GetFilterIDs(); len(ids) != 2 || ids[0] != 0 || ids[1] != 2 {
		t.Fatalf("getFeed settings filter_ids = %v, want [0 2]", ids)
	}
	if !settings.GetExcludeArchive() {
		t.Fatalf("getFeed settings exclude_archive = false, want true")
	}
	got, err := f.router.onFeedGetSettings(f.viewerCtx(), &tg.FeedGetSettingsRequest{})
	if err != nil {
		t.Fatalf("getSettings: %v", err)
	}
	if ids := got.GetFilterIDs(); len(ids) != 2 || ids[0] != 0 || ids[1] != 2 {
		t.Fatalf("getSettings filter_ids = %v, want the persisted [0 2]", ids)
	}
	if !got.GetExcludeArchive() {
		t.Fatalf("getSettings exclude_archive = false, want the persisted true")
	}
}

// A source selection that canonicalizes to nothing (all-negative ids) must not
// serve an empty feed; it falls back to the legacy filter_id source.
func TestLayer237FeedAllNegativeSourcesFallBack(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.viewer.ID, "", "Source Negative")
	f.post(channel.ID, f.viewer.ID, 1, "one", 1700000100)
	req := &tg.FeedGetFeedRequest{Limit: 10}
	source := tg.FeedSourcesSettings{}
	source.SetFilterIDs([]int{-1, -2})
	req.SetSettings(source)
	page, err := f.router.onFeedGetFeed(f.viewerCtx(), req)
	if err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	if messages := page.(*tg.FeedFeedMessages).Messages; len(messages) != 1 {
		t.Fatalf("all-negative sources messages = %d, want the legacy feed's 1", len(messages))
	}
}

// countingChannels wraps the channel service and counts GetHistory calls so a
// test can assert hidden channels are dropped before their history is read.
type countingChannels struct {
	*appchannels.Service
	getHistory int
}

func (c *countingChannels) GetHistory(ctx context.Context, userID int64, filter domain.ChannelHistoryFilter) (domain.ChannelHistory, error) {
	c.getHistory++
	return c.Service.GetHistory(ctx, userID, filter)
}

// Hidden channels are excluded from the feed before their history is fetched,
// and do not leak into the returned chats vector.
func TestLayer237FeedHiddenChannelsNotRead(t *testing.T) {
	f := newFeedFixture(t)
	spy := &countingChannels{Service: f.channels()}
	f.router.deps.Channels = spy
	hidden := f.broadcast(f.viewer.ID, "", "Hidden Source")
	visible := f.broadcast(f.viewer.ID, "", "Visible Source")
	f.post(hidden.ID, f.viewer.ID, 1, "hidden post", 1700000100)
	f.post(visible.ID, f.viewer.ID, 2, "visible post", 1700000200)
	if err := f.feed.SetFeedHiddenChannel(f.ctx, f.viewer.ID, domain.Peer{Type: domain.PeerTypeChannel, ID: hidden.ID}, 10); err != nil {
		t.Fatalf("SetFeedHiddenChannel: %v", err)
	}
	page, err := f.router.onFeedGetFeed(f.viewerCtx(), &tg.FeedGetFeedRequest{Limit: 10})
	if err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	out := page.(*tg.FeedFeedMessages)
	for _, message := range out.Messages {
		if message.(*tg.Message).Message == "hidden post" {
			t.Fatal("hidden channel's post leaked into the feed")
		}
	}
	for _, chat := range out.Chats {
		if channel, ok := chat.(*tg.Channel); ok && channel.ID == hidden.ID {
			t.Fatal("hidden channel leaked into the returned chats")
		}
	}
	if spy.getHistory != 1 {
		t.Fatalf("GetHistory calls = %d, want 1 (hidden channel skipped)", spy.getHistory)
	}
}

// linkedHiddenChannels injects a hidden channel as a referenced
// (history.Channels) projection, so the hidden filter on that path can be
// exercised.
type linkedHiddenChannels struct {
	*appchannels.Service
	hidden domain.Channel
}

func (c *linkedHiddenChannels) GetHistory(ctx context.Context, userID int64, filter domain.ChannelHistoryFilter) (domain.ChannelHistory, error) {
	history, err := c.Service.GetHistory(ctx, userID, filter)
	if err != nil {
		return history, err
	}
	history.Channels = append(history.Channels, c.hidden)
	return history, nil
}

// A hidden channel surfaced as a referenced channel by GetHistory is not returned
// in the chats vector.
func TestLayer237FeedHiddenLinkedChannelNotSurfaced(t *testing.T) {
	f := newFeedFixture(t)
	visible := f.broadcast(f.viewer.ID, "", "Visible Linked")
	f.post(visible.ID, f.viewer.ID, 1, "one", 1700000100)
	hidden := f.broadcast(f.viewer.ID, "", "Hidden Linked")
	if err := f.feed.SetFeedHiddenChannel(f.ctx, f.viewer.ID, domain.Peer{Type: domain.PeerTypeChannel, ID: hidden.ID}, 10); err != nil {
		t.Fatalf("SetFeedHiddenChannel: %v", err)
	}
	f.router.deps.Channels = &linkedHiddenChannels{Service: f.channels(), hidden: hidden}
	page, err := f.router.onFeedGetFeed(f.viewerCtx(), &tg.FeedGetFeedRequest{Limit: 10})
	if err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	for _, chat := range page.(*tg.FeedFeedMessages).Chats {
		if channel, ok := chat.(*tg.Channel); ok && channel.ID == hidden.ID {
			t.Fatal("hidden linked channel surfaced in the chats vector")
		}
	}
}

// A large add_offset is a skip count, not a rejection: it is clamped for the
// page-size computation and simply yields an empty page past the end.
func TestLayer237FeedLargeAddOffsetNotRejected(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.viewer.ID, "", "AddOffset")
	f.post(channel.ID, f.viewer.ID, 1, "one", 1700000100)
	if _, err := f.router.onFeedGetFeed(f.viewerCtx(), &tg.FeedGetFeedRequest{Limit: 10, AddOffset: domain.MaxFeedLimit + 1}); err != nil {
		t.Fatalf("getFeed with a large add_offset: %v", err)
	}
}

// exclude_archive is applied to the effective source set for collection/echo,
// while the raw selection (including the archive folder) is what gets stored, so
// toggling exclude_archive off can restore it.
func TestLayer237FeedExcludeArchiveApplied(t *testing.T) {
	f := newFeedFixture(t)
	req := &tg.FeedGetFeedRequest{Limit: 10}
	source := tg.FeedSourcesSettings{}
	source.SetFilterIDs([]int{domain.DialogMainFolderID, domain.DialogArchiveFolderID})
	source.SetExcludeArchive(true)
	req.SetSettings(source)
	page, err := f.router.onFeedGetFeed(f.viewerCtx(), req)
	if err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	settings := page.(*tg.FeedFeedMessages).Settings
	// The response echoes the selection (archive folder retained) with the
	// exclusion as a separate flag, so a client echoing it back cannot drop the
	// archive folder; the effective collection set strips it.
	if ids := settings.GetFilterIDs(); len(ids) != 2 || ids[0] != domain.DialogMainFolderID || ids[1] != domain.DialogArchiveFolderID {
		t.Fatalf("echoed filter_ids = %v, want the selection [%d %d]", ids, domain.DialogMainFolderID, domain.DialogArchiveFolderID)
	}
	if !settings.GetExcludeArchive() {
		t.Fatal("exclude_archive = false, want true")
	}
	got, err := f.router.onFeedGetSettings(f.viewerCtx(), &tg.FeedGetSettingsRequest{})
	if err != nil {
		t.Fatalf("getSettings: %v", err)
	}
	// The stored selection keeps the archive folder; only the effective set strips it.
	if ids := got.GetFilterIDs(); len(ids) != 2 || ids[0] != domain.DialogMainFolderID || ids[1] != domain.DialogArchiveFolderID {
		t.Fatalf("stored filter_ids = %v, want [%d %d] (archive kept)", ids, domain.DialogMainFolderID, domain.DialogArchiveFolderID)
	}
	if !got.GetExcludeArchive() {
		t.Fatal("stored exclude_archive = false, want true")
	}
}

// A later folder-only request (no exclude_archive flag) keeps the stored archive
// folder: persisting the effective set would erase it permanently.
func TestLayer237FeedArchiveFolderNotErased(t *testing.T) {
	f := newFeedFixture(t)
	req := &tg.FeedGetFeedRequest{Limit: 10}
	src := tg.FeedSourcesSettings{}
	src.SetFilterIDs([]int{domain.DialogMainFolderID, domain.DialogArchiveFolderID})
	src.SetExcludeArchive(true)
	req.SetSettings(src)
	if _, err := f.router.onFeedGetFeed(f.viewerCtx(), req); err != nil {
		t.Fatalf("getFeed 1: %v", err)
	}
	// Re-select the same folders without the exclude flag.
	req2 := &tg.FeedGetFeedRequest{Limit: 10}
	src2 := tg.FeedSourcesSettings{}
	src2.SetFilterIDs([]int{domain.DialogMainFolderID, domain.DialogArchiveFolderID})
	req2.SetSettings(src2)
	if _, err := f.router.onFeedGetFeed(f.viewerCtx(), req2); err != nil {
		t.Fatalf("getFeed 2: %v", err)
	}
	stored, found, err := f.feed.GetFeedSettings(f.ctx, f.viewer.ID)
	if err != nil || !found {
		t.Fatalf("GetFeedSettings found=%v err=%v", found, err)
	}
	if len(stored.FilterIDs) != 2 || stored.FilterIDs[1] != domain.DialogArchiveFolderID {
		t.Fatalf("stored filter_ids = %v, want the archive folder retained", stored.FilterIDs)
	}
}

// An explicit but all-invalid filter_ids must not overwrite the viewer's saved
// source folders; the legacy fallback is served and the stored set is kept.
func TestLayer237FeedAllInvalidFilterIDsKeepsStored(t *testing.T) {
	f := newFeedFixture(t)
	if err := f.feed.SetFeedSources(f.ctx, f.viewer.ID, []int{domain.DialogMainFolderID, 2}, false); err != nil {
		t.Fatalf("SetFeedSources: %v", err)
	}
	req := &tg.FeedGetFeedRequest{Limit: 10}
	src := tg.FeedSourcesSettings{}
	src.SetFilterIDs([]int{-1, -2})
	req.SetSettings(src)
	page, err := f.router.onFeedGetFeed(f.viewerCtx(), req)
	if err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	if ids := page.(*tg.FeedFeedMessages).Settings.GetFilterIDs(); len(ids) != 1 || ids[0] != domain.DialogMainFolderID {
		t.Fatalf("echoed filter_ids = %v, want the effective legacy [%d]", ids, domain.DialogMainFolderID)
	}
	stored, found, err := f.feed.GetFeedSettings(f.ctx, f.viewer.ID)
	if err != nil || !found {
		t.Fatalf("GetFeedSettings found=%v err=%v", found, err)
	}
	if len(stored.FilterIDs) != 2 || stored.FilterIDs[0] != domain.DialogMainFolderID || stored.FilterIDs[1] != 2 {
		t.Fatalf("stored filter_ids = %v, want [%d 2] (not overwritten)", stored.FilterIDs, domain.DialogMainFolderID)
	}
}

// An explicit empty/all-invalid filter_ids still honors a present exclude_archive
// flag in the fallback branch.
func TestLayer237FeedEmptySourcesHonorsExcludeFlag(t *testing.T) {
	f := newFeedFixture(t)
	req := &tg.FeedGetFeedRequest{Limit: 10}
	src := tg.FeedSourcesSettings{}
	src.SetFilterIDs([]int{-1}) // canonicalizes to empty
	src.SetExcludeArchive(true)
	req.SetSettings(src)
	page, err := f.router.onFeedGetFeed(f.viewerCtx(), req)
	if err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	if !page.(*tg.FeedFeedMessages).Settings.GetExcludeArchive() {
		t.Fatal("exclude_archive flag ignored in the empty-vector fallback")
	}
}

// An explicit empty/all-invalid filter_ids plus exclude_archive persists the
// exclusion while keeping the stored folders.
func TestLayer237FeedInvalidSourcesPersistsExcludeFlag(t *testing.T) {
	f := newFeedFixture(t)
	if err := f.feed.SetFeedSources(f.ctx, f.viewer.ID, []int{domain.DialogMainFolderID, 2}, false); err != nil {
		t.Fatalf("SetFeedSources: %v", err)
	}
	req := &tg.FeedGetFeedRequest{Limit: 10}
	src := tg.FeedSourcesSettings{}
	src.SetFilterIDs([]int{-1}) // canonicalizes to empty
	src.SetExcludeArchive(true)
	req.SetSettings(src)
	if _, err := f.router.onFeedGetFeed(f.viewerCtx(), req); err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	stored, found, err := f.feed.GetFeedSettings(f.ctx, f.viewer.ID)
	if err != nil || !found {
		t.Fatalf("GetFeedSettings found=%v err=%v", found, err)
	}
	if !stored.ExcludeArchive {
		t.Fatal("explicit exclude_archive flag was not persisted")
	}
	if len(stored.FilterIDs) != 2 || stored.FilterIDs[1] != 2 {
		t.Fatalf("stored filter_ids = %v, want the stored folders kept", stored.FilterIDs)
	}
}

// An exclude_archive-only FeedSourcesSettings (flag set, no filter_ids) is
// applied and persisted, keeping the stored folders.
func TestLayer237FeedExcludeArchiveOnlyPersists(t *testing.T) {
	f := newFeedFixture(t)
	if err := f.feed.SetFeedSources(f.ctx, f.viewer.ID, []int{domain.DialogMainFolderID, 2}, false); err != nil {
		t.Fatalf("SetFeedSources: %v", err)
	}
	req := &tg.FeedGetFeedRequest{Limit: 10}
	src := tg.FeedSourcesSettings{}
	src.SetExcludeArchive(true) // no filter_ids
	req.SetSettings(src)
	page, err := f.router.onFeedGetFeed(f.viewerCtx(), req)
	if err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	settings := page.(*tg.FeedFeedMessages).Settings
	if !settings.GetExcludeArchive() {
		t.Fatal("exclude_archive-only settings was ignored")
	}
	if ids := settings.GetFilterIDs(); len(ids) != 2 || ids[0] != domain.DialogMainFolderID || ids[1] != 2 {
		t.Fatalf("filter_ids = %v, want the stored [%d 2]", ids, domain.DialogMainFolderID)
	}
	stored, found, err := f.feed.GetFeedSettings(f.ctx, f.viewer.ID)
	if err != nil || !found || !stored.ExcludeArchive {
		t.Fatalf("stored = %+v found=%v err=%v, want exclude_archive persisted", stored, found, err)
	}
}

// A FeedSourcesSettings with filter_ids but no exclude_archive flag clears the
// stored exclusion: the flag's absence is false, so a client can turn it off.
func TestLayer237FeedPartialSettingsClearsExcludeArchive(t *testing.T) {
	f := newFeedFixture(t)
	if err := f.feed.SetFeedSources(f.ctx, f.viewer.ID, []int{domain.DialogMainFolderID, 2}, true); err != nil {
		t.Fatalf("SetFeedSources: %v", err)
	}
	req := &tg.FeedGetFeedRequest{Limit: 10}
	src := tg.FeedSourcesSettings{}
	src.SetFilterIDs([]int{domain.DialogMainFolderID}) // no exclude_archive flag -> false
	req.SetSettings(src)
	page, err := f.router.onFeedGetFeed(f.viewerCtx(), req)
	if err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	if page.(*tg.FeedFeedMessages).Settings.GetExcludeArchive() {
		t.Fatal("exclude_archive not cleared by a folder-only settings object")
	}
	stored, found, err := f.feed.GetFeedSettings(f.ctx, f.viewer.ID)
	if err != nil || !found {
		t.Fatalf("GetFeedSettings found=%v err=%v", found, err)
	}
	if stored.ExcludeArchive {
		t.Fatal("stored exclude_archive not cleared by a folder-only settings object")
	}
}

// failInterestFeed fails GetFeedInterestCategories so the getForYou failure mode
// can be exercised.
type failInterestFeed struct{ *memory.FeedStore }

func (failInterestFeed) GetFeedInterestCategories(context.Context, int64) ([]int, error) {
	return nil, errInterestStore
}

var errInterestStore = errors.New("interest store unavailable")

// failSecondGetFeedSettings fails the second GetFeedSettings (a settings setter's
// post-write read), so the committed-write fallback can be exercised.
type failSecondGetFeedSettings struct {
	*memory.FeedStore
	calls int
}

func (s *failSecondGetFeedSettings) GetFeedSettings(ctx context.Context, userID int64) (store.FeedSettings, bool, error) {
	s.calls++
	if s.calls >= 2 {
		return store.FeedSettings{}, false, errors.New("feed settings read failed")
	}
	return s.FeedStore.GetFeedSettings(ctx, userID)
}

// A committed settings write whose post-write read fails is reported as committed,
// not as a failed mutation.
func TestLayer237SetSelectedTabReportsCommittedOnReadFailure(t *testing.T) {
	feed := &failSecondGetFeedSettings{FeedStore: memory.NewFeedStore()}
	r := New(Config{}, Deps{Feed: feed, NewsFeed: domain.NewsFeedEnabled}, zaptest.NewLogger(t), clock.System)
	settings, err := r.onFeedSetSelectedTab(WithUserID(context.Background(), 42), &tg.FeedSetSelectedTabRequest{OpenAdded: true})
	if err != nil {
		t.Fatalf("setSelectedTab: %v", err)
	}
	if !settings.GetOpenAdded() {
		t.Fatalf("settings = %#v, want open_added reflected despite the read failure", settings)
	}
}

func TestLayer237SetForYouReportsCommittedOnReadFailure(t *testing.T) {
	feed := &failSecondGetFeedSettings{FeedStore: memory.NewFeedStore()}
	r := New(Config{}, Deps{Feed: feed, NewsFeed: domain.NewsFeedEnabled}, zaptest.NewLogger(t), clock.System)
	req := &tg.FeedSetForYouSettingsRequest{}
	req.SetTranslateToLang("en")
	settings, err := r.onFeedSetForYouSettings(WithUserID(context.Background(), 42), req)
	if err != nil {
		t.Fatalf("setForYouSettings: %v", err)
	}
	if value, ok := settings.GetForYouTranslateToLang(); !ok || value != "en" {
		t.Fatalf("settings = %#v, want translate_to_lang reflected despite the read failure", settings)
	}
}

// A SetFeedSources failure on the read path is best-effort: the feed page is
// still returned.
func TestLayer237FeedSourcePersistFailureServesPage(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.viewer.ID, "", "Persist Fail")
	f.post(channel.ID, f.viewer.ID, 1, "one", 1700000100)
	f.router.deps.Feed = failSourcesFeed{f.feed}
	req := &tg.FeedGetFeedRequest{Limit: 10}
	src := tg.FeedSourcesSettings{}
	src.SetFilterIDs([]int{domain.DialogMainFolderID})
	req.SetSettings(src)
	page, err := f.router.onFeedGetFeed(f.viewerCtx(), req)
	if err != nil {
		t.Fatalf("getFeed should still serve on a persist failure: %v", err)
	}
	if messages := page.(*tg.FeedFeedMessages).Messages; len(messages) != 1 {
		t.Fatalf("getFeed messages = %d, want the served page", len(messages))
	}
}

type failSourcesFeed struct{ *memory.FeedStore }

func (failSourcesFeed) SetFeedSources(context.Context, int64, []int, bool) error {
	return errSourcesStore
}

var errSourcesStore = errors.New("sources store unavailable")

// trackerFeed counts SetFeedSources calls and can fail the hidden-channel read.
type trackerFeed struct {
	*memory.FeedStore
	setSourcesCalls int
	failHidden      bool
}

func (t *trackerFeed) SetFeedSources(ctx context.Context, userID int64, ids []int, exclude bool) error {
	t.setSourcesCalls++
	return t.FeedStore.SetFeedSources(ctx, userID, ids, exclude)
}

func (t *trackerFeed) ListFeedHiddenChannels(ctx context.Context, userID int64, limit int) ([]store.FeedHiddenChannel, error) {
	if t.failHidden {
		return nil, errors.New("hidden read failed")
	}
	return t.FeedStore.ListFeedHiddenChannels(ctx, userID, limit)
}

// A getFeed that fails after parsing the source selection must not persist it.
func TestLayer237FeedFailureDoesNotPersistSources(t *testing.T) {
	f := newFeedFixture(t)
	tr := &trackerFeed{FeedStore: f.feed, failHidden: true}
	f.router.deps.Feed = tr
	req := &tg.FeedGetFeedRequest{Limit: 10}
	src := tg.FeedSourcesSettings{}
	src.SetFilterIDs([]int{domain.DialogMainFolderID, 2})
	req.SetSettings(src)
	if _, err := f.router.onFeedGetFeed(f.viewerCtx(), req); err == nil {
		t.Fatal("getFeed should fail on the hidden-channel read")
	}
	if tr.setSourcesCalls != 0 {
		t.Fatalf("SetFeedSources called %d times despite the failure", tr.setSourcesCalls)
	}
}

// Serving the Added tab must not rewrite the regular-feed source selection.
func TestLayer237FeedAddedTabDoesNotPersistSources(t *testing.T) {
	f := newFeedFixture(t)
	news := f.broadcast(f.viewer.ID, "", "Added Persist")
	if err := f.feed.AddFeedNewsChannel(f.ctx, f.viewer.ID, news.ID, 1); err != nil {
		t.Fatalf("AddFeedNewsChannel: %v", err)
	}
	if err := f.feed.SetFeedSources(f.ctx, f.viewer.ID, []int{domain.DialogMainFolderID, 2}, false); err != nil {
		t.Fatalf("SetFeedSources: %v", err)
	}
	ctx := WithLayer(f.viewerCtx(), 237)
	if _, err := f.router.onFeedSetSelectedTab(ctx, &tg.FeedSetSelectedTabRequest{OpenAdded: true}); err != nil {
		t.Fatalf("setSelectedTab: %v", err)
	}
	req := &tg.FeedGetFeedRequest{Limit: 10}
	src := tg.FeedSourcesSettings{}
	src.SetFilterIDs([]int{7})
	req.SetSettings(src)
	if _, err := f.router.onFeedGetFeed(ctx, req); err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	stored, found, err := f.feed.GetFeedSettings(f.ctx, f.viewer.ID)
	if err != nil || !found {
		t.Fatalf("GetFeedSettings found=%v err=%v", found, err)
	}
	if len(stored.FilterIDs) != 2 || stored.FilterIDs[1] != 2 {
		t.Fatalf("stored filter_ids = %v, want the regular selection untouched on the Added tab", stored.FilterIDs)
	}
}

// A GetFeedInterestCategories store failure is best-effort: the For-You page is
// still served, just without the interest-categories prompt.
func TestLayer237ForYouInterestStoreErrorServesPage(t *testing.T) {
	r := New(Config{}, Deps{Feed: failInterestFeed{memory.NewFeedStore()}}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 42)
	result, err := r.onFeedGetForYou(ctx, &tg.FeedGetForYouRequest{Limit: 5})
	if err != nil {
		t.Fatalf("getForYou store error = %v, want a served page", err)
	}
	for _, item := range result.Items {
		if _, ok := item.(*tg.FeedItemInterestCategories); ok {
			t.Fatal("interest-categories prompt shown despite the store failure")
		}
	}
}

// A for_news join must not require member-scoped access before joining: a private
// channel the caller has not joined yet is still joinable with a valid access
// hash, and the join validates that hash itself.
func TestLayer237ForNewsJoinsPrivateChannel(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.owner.ID, "", "Private News")
	input := &tg.InputChannel{ChannelID: channel.ID, AccessHash: channel.AccessHash}
	if _, err := f.router.onChannelsJoinChannelForNews(f.viewerCtx(), input); err != nil {
		t.Fatalf("for_news private join: %v", err)
	}
	if added, _ := f.feed.IsFeedNewsChannel(f.ctx, f.viewer.ID, channel.ID); !added {
		t.Fatal("private channel not recorded in News")
	}
}

// An exclude_archive selection that removes every source (only the archive was
// selected) falls back to the legacy filter_id instead of serving an empty feed,
// and reports the exclusion as not applied so the settings match the content.
func TestLayer237FeedExcludeArchiveEmptyFallsBack(t *testing.T) {
	f := newFeedFixture(t)
	channel := f.broadcast(f.viewer.ID, "", "Archive Fallback")
	f.post(channel.ID, f.viewer.ID, 1, "one", 1700000100)
	req := &tg.FeedGetFeedRequest{Limit: 10}
	source := tg.FeedSourcesSettings{}
	source.SetFilterIDs([]int{domain.DialogArchiveFolderID})
	source.SetExcludeArchive(true)
	req.SetSettings(source)
	page, err := f.router.onFeedGetFeed(f.viewerCtx(), req)
	if err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	out := page.(*tg.FeedFeedMessages)
	if len(out.Messages) != 1 {
		t.Fatalf("archive-only exclude messages = %d, want the legacy feed's 1", len(out.Messages))
	}
	if ids := out.Settings.GetFilterIDs(); len(ids) != 1 || ids[0] != domain.DialogMainFolderID {
		t.Fatalf("filter_ids = %v, want the legacy [%d]", ids, domain.DialogMainFolderID)
	}
	if out.Settings.GetExcludeArchive() {
		t.Fatal("exclude_archive = true, want false (exclusion could not be honored)")
	}
	// The stored selection matches the served one, so feed.getSettings cannot
	// later serve the archive the caller asked to exclude.
	stored, found, err := f.feed.GetFeedSettings(f.ctx, f.viewer.ID)
	if err != nil || !found {
		t.Fatalf("GetFeedSettings found=%v err=%v", found, err)
	}
	if len(stored.FilterIDs) != 1 || stored.FilterIDs[0] != domain.DialogMainFolderID || stored.ExcludeArchive {
		t.Fatalf("stored = %+v, want the effective legacy selection with no exclusion", stored)
	}
}

// A 237+ getFeed without FeedSourcesSettings serves and echoes the viewer's
// stored selection, so feed.getFeed and feed.getSettings agree.
func TestLayer237FeedNoSettingsServesStoredSelection(t *testing.T) {
	f := newFeedFixture(t)
	if err := f.feed.SetFeedSources(f.ctx, f.viewer.ID, []int{domain.DialogMainFolderID, 2}, true); err != nil {
		t.Fatalf("SetFeedSources: %v", err)
	}
	page, err := f.router.onFeedGetFeed(WithLayer(f.viewerCtx(), 237), &tg.FeedGetFeedRequest{Limit: 10})
	if err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	settings := page.(*tg.FeedFeedMessages).Settings
	if ids := settings.GetFilterIDs(); len(ids) != 2 || ids[0] != domain.DialogMainFolderID || ids[1] != 2 {
		t.Fatalf("filter_ids = %v, want the stored [%d 2]", ids, domain.DialogMainFolderID)
	}
	if !settings.GetExcludeArchive() {
		t.Fatal("exclude_archive = false, want the stored true")
	}
	// A viewer with no stored selection still falls back to the legacy filter_id.
	empty := newFeedFixture(t)
	page2, err := empty.router.onFeedGetFeed(WithLayer(empty.viewerCtx(), 237), &tg.FeedGetFeedRequest{Limit: 10, FilterID: 0})
	if err != nil {
		t.Fatalf("getFeed(no stored): %v", err)
	}
	if ids := page2.(*tg.FeedFeedMessages).Settings.GetFilterIDs(); len(ids) != 1 || ids[0] != domain.DialogMainFolderID {
		t.Fatalf("filter_ids = %v, want the legacy [%d]", ids, domain.DialogMainFolderID)
	}
}

// A FeedSourcesSettings without filter_ids (empty or exclude_archive-only) must
// not reset the viewer's stored source folders; the absent exclude flag clears the
// stored exclusion.
func TestLayer237FeedEmptySettingsKeepsStoredSources(t *testing.T) {
	f := newFeedFixture(t)
	if err := f.feed.SetFeedSources(f.ctx, f.viewer.ID, []int{domain.DialogMainFolderID, 2}, true); err != nil {
		t.Fatalf("SetFeedSources: %v", err)
	}
	req := &tg.FeedGetFeedRequest{Limit: 10}
	req.SetSettings(tg.FeedSourcesSettings{}) // present, no filter_ids, no exclude flag
	page, err := f.router.onFeedGetFeed(f.viewerCtx(), req)
	if err != nil {
		t.Fatalf("getFeed: %v", err)
	}
	settings := page.(*tg.FeedFeedMessages).Settings
	if ids := settings.GetFilterIDs(); len(ids) != 2 || ids[0] != domain.DialogMainFolderID || ids[1] != 2 {
		t.Fatalf("echoed filter_ids = %v, want the stored [%d 2]", ids, domain.DialogMainFolderID)
	}
	if settings.GetExcludeArchive() {
		t.Fatal("echoed exclude_archive = true, want the absent flag cleared")
	}
	stored, found, err := f.feed.GetFeedSettings(f.ctx, f.viewer.ID)
	if err != nil || !found {
		t.Fatalf("GetFeedSettings found=%v err=%v", found, err)
	}
	if len(stored.FilterIDs) != 2 || stored.FilterIDs[0] != domain.DialogMainFolderID || stored.FilterIDs[1] != 2 {
		t.Fatalf("stored filter_ids = %v, want [%d 2] (not reset)", stored.FilterIDs, domain.DialogMainFolderID)
	}
	if stored.ExcludeArchive {
		t.Fatal("stored exclude_archive = true, want cleared by the absent flag")
	}
}

// The response hash covers the For-You translation settings that the returned
// settings carry, so a change invalidates a cached page.
func TestFeedResponseHashCoversForYouSettings(t *testing.T) {
	base := feedResponseHash(0, nil, feedPos{}, false, store.FeedSettings{FilterIDs: []int{0}}, []int{0}, nil)
	lang := feedResponseHash(0, nil, feedPos{}, false, store.FeedSettings{FilterIDs: []int{0}, ForYouTranslateToLang: "en"}, []int{0}, nil)
	langs := feedResponseHash(0, nil, feedPos{}, false, store.FeedSettings{FilterIDs: []int{0}, ForYouDoNotTranslateLangs: []string{"de"}}, []int{0}, nil)
	if base == lang || base == langs || lang == langs {
		t.Fatal("feedResponseHash does not cover the For-You translation settings")
	}
}

// Selecting the Added tab with no resolvable News channels falls back to the
// regular feed, and feed.readFeed writes the regular-feed watermark (not the
// Added key) so the unread marker cannot drift.
func TestLayer237FeedOpenAddedFallbackUsesRegularWatermark(t *testing.T) {
	f := newFeedFixture(t)
	if _, err := f.router.onFeedSetSelectedTab(f.viewerCtx(), &tg.FeedSetSelectedTabRequest{OpenAdded: true}); err != nil {
		t.Fatalf("setSelectedTab: %v", err)
	}
	pos := tg.FeedPosition{Date: 1700000300, Peer: &tg.PeerChannel{ChannelID: 555}, ID: 7}
	if _, err := f.router.onFeedReadFeed(f.viewerCtx(), &tg.FeedReadFeedRequest{FilterID: 0, MaxPosition: pos}); err != nil {
		t.Fatalf("readFeed: %v", err)
	}
	regular, found, err := f.feed.GetFeedReadState(f.ctx, f.viewer.ID, 0)
	if err != nil || !found || regular.MsgID != 7 {
		t.Fatalf("regular watermark = %+v found=%v err=%v, want msg 7", regular, found, err)
	}
	if _, found, _ := f.feed.GetFeedReadState(f.ctx, f.viewer.ID, feedWatermarkFilterID(0, true)); found {
		t.Fatal("Added watermark written for a regular-feed fallback")
	}
}
