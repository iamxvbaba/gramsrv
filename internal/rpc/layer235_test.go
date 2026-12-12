package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"github.com/iamxvbaba/td/tlprofile"
	"go.uber.org/zap/zaptest"

	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

// Layer 235 stays a supported exact profile once the canonical schema advances.
func TestLayer235IsSupportedProfile(t *testing.T) {
	profile, ok := tlprofile.ResolveProfile(235)
	if !ok || profile != tlprofile.Profile235 {
		t.Fatalf("ResolveProfile(235) = %d, %v, want Profile235", profile, ok)
	}
	if !isSupportedLayer(235) {
		t.Fatal("isSupportedLayer(235) = false, want true")
	}
}

// Every Layer 235 method must be explicitly registered so a Layer 235 client
// gets a scoped error instead of the unhandled-RPC compatibility trace.
func TestLayer235MethodsRegistered(t *testing.T) {
	r := New(Config{}, Deps{}, zaptest.NewLogger(t), clock.System)
	methods := []tlprofile.SemanticID{
		tlprofile.SemanticMethodFeedGetFeed,
		tlprofile.SemanticMethodFeedReadFeed,
		tlprofile.SemanticMethodFeedGetForYou,
		tlprofile.SemanticMethodFeedGetInterestCategories,
		tlprofile.SemanticMethodFeedSetInterestCategories,
		tlprofile.SemanticMethodFeedLikePost,
		tlprofile.SemanticMethodFeedDislikePost,
		tlprofile.SemanticMethodMessagesReportFeedEvents,
		tlprofile.SemanticMethodMessagesReportNotSpam,
		tlprofile.SemanticMethodMessagesGetVoipModels,
		tlprofile.SemanticMethodChannelsEditChannelNews,
		tlprofile.SemanticMethodBotsSetBotSettings,
		tlprofile.SemanticMethodBotsGetProfileWidgetQueryAnswer,
		tlprofile.SemanticMethodBotsEditProfileWidgetData,
		tlprofile.SemanticMethodBotsEditProfileWidgetChatData,
		tlprofile.SemanticMethodBotsGetProfileWidgetPublicData,
		tlprofile.SemanticMethodPaymentsGetResaleStarGiftsMerged,
	}
	for _, method := range methods {
		if !r.dispatcher.Has(method) {
			t.Fatalf("Layer 235 method %#016x is not registered", uint64(method))
		}
	}
}

// messages.getVoipModels answers a bounded empty vector, mirroring
// messages.getTranscriptionModels, so the dispatch path stays wired.
func TestLayer235GetVoipModelsEmpty(t *testing.T) {
	r := New(Config{}, Deps{}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 7)
	models, err := r.onMessagesGetVoipModels(ctx, &tg.MessagesGetVoipModelsRequest{})
	if err != nil {
		t.Fatalf("handler err = %v", err)
	}
	if models == nil || len(models) != 0 {
		t.Fatalf("models = %#v, want an empty non-nil vector", models)
	}
	if _, method := dispatchExactLayerRPCTest(t, r, ctx, tlprofile.ProfileCanonical, &tg.MessagesGetVoipModelsRequest{}); method != "messages.getVoipModels" {
		t.Fatalf("method = %q", method)
	}
}

// messages.reportNotSpam (Layer 235) is handled, not a fail-closed stub: at
// canonical it reaches the handler and succeeds. An isolated router with no
// PeerSpam store makes the clearing a no-op, so the reachability check stays
// independent of the persistence wiring (covered by the spam-flag tests).
func TestLayer235ReportNotSpamDispatchesAtCanonical(t *testing.T) {
	r := New(Config{}, Deps{}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 7)
	request := &tg.MessagesReportNotSpamRequest{Peer: &tg.InputPeerSelf{}}
	body := encodeExactLayerRPC(t, tlprofile.ProfileCanonical, request)
	admitted, err := r.AdmitLayer(tlprofile.ProfileCanonical, &body, tlprofile.Limits{})
	if err != nil {
		t.Fatalf("admit canonical %T: %v", request, err)
	}
	if _, _, err := r.DispatchAdmitted(ctx, [8]byte{}, 0, 0, 0, admitted); err != nil {
		t.Fatalf("dispatch canonical %T err = %v, want nil", request, err)
	}
}

// channels.editChannelNews (Layer 235) toggles channel.in_news for an admin and
// projects it back in the returned channel state.
func TestLayer235EditChannelNews(t *testing.T) {
	f := newRPCChannelFixture(t)
	owner := f.user(23501, "15550023501", "Owner")
	created, err := f.router.onChannelsCreateChannel(f.userCtx(owner), &tg.ChannelsCreateChannelRequest{
		Title:     "News",
		Broadcast: true,
	})
	if err != nil {
		t.Fatalf("create broadcast channel: %v", err)
	}
	channel := created.(*tg.Updates).Chats[0].(*tg.Channel)

	request := &tg.ChannelsEditChannelNewsRequest{Channel: inputChannel(channel), News: true}
	result, method := dispatchExactLayerRPCTest(t, f.router, f.userCtx(owner), tlprofile.ProfileCanonical, request)
	if method != "channels.editChannelNews" {
		t.Fatalf("method = %q", method)
	}
	updates, ok := dispatchCanonicalValue(result).(*tg.Updates)
	if !ok || len(updates.Chats) != 1 {
		t.Fatalf("editChannelNews result = %#v, want updates with the channel", dispatchCanonicalValue(result))
	}
	chat, ok := updates.Chats[0].(*tg.Channel)
	if !ok || !chat.InNews {
		t.Fatalf("channel projection = %#v, want in_news", updates.Chats[0])
	}
	stored, err := f.channels.GetChannelByID(f.ctx, channel.ID)
	if err != nil {
		t.Fatalf("load channel %d: %v", channel.ID, err)
	}
	if !stored.InNews {
		t.Fatal("stored channel InNews = false, want true")
	}
}

// in_news is a broadcast news-source flag: a megagroup must not store it.
func TestLayer235EditChannelNewsRejectsMegagroup(t *testing.T) {
	f := newRPCChannelFixture(t)
	owner := f.user(23503, "15550023503", "Owner")
	created, err := f.router.onChannelsCreateChannel(f.userCtx(owner), &tg.ChannelsCreateChannelRequest{
		Title:     "Group",
		Megagroup: true,
	})
	if err != nil {
		t.Fatalf("create megagroup: %v", err)
	}
	channel := created.(*tg.Updates).Chats[0].(*tg.Channel)
	if _, err := f.router.onChannelsEditChannelNews(f.userCtx(owner), &tg.ChannelsEditChannelNewsRequest{
		Channel: inputChannel(channel), News: true,
	}); !tgerr.Is(err, "CHAT_NOT_MODIFIED") {
		t.Fatalf("editChannelNews on a megagroup err = %v, want CHAT_NOT_MODIFIED", err)
	}
}

// channels.joinChannel with the Layer 235 for_news flag joins the channel and
// records it in the caller's per-user News "Added" list (feed.getFeed). The
// caller here already owns the channel, which exercises the already-member path.
func TestLayer235JoinChannelForNewsAddsToNewsFeed(t *testing.T) {
	f := newRPCChannelFixture(t)
	f.router.deps.Feed = memory.NewFeedStore()
	owner := f.user(23504, "15550023504", "Owner")
	created, err := f.router.onChannelsCreateChannel(f.userCtx(owner), &tg.ChannelsCreateChannelRequest{
		Title:     "News Source",
		Broadcast: true,
	})
	if err != nil {
		t.Fatalf("create broadcast channel: %v", err)
	}
	channel := created.(*tg.Updates).Chats[0].(*tg.Channel)
	result, err := f.router.onChannelsJoinChannelForNews(f.userCtx(owner), inputChannel(channel))
	if err != nil {
		t.Fatalf("for_news join: %v", err)
	}
	if _, ok := result.(*tg.MessagesChatInviteJoinResultOk); !ok {
		t.Fatalf("for_news join result = %T, want chatInviteJoinResultOk", result)
	}
	added, err := f.router.deps.Feed.IsFeedNewsChannel(f.ctx, owner.ID, channel.ID)
	if err != nil || !added {
		t.Fatalf("news channel recorded = %v, err = %v, want true", added, err)
	}
}

// Without a Feed store the for_news join cannot record the News list and fails
// closed rather than silently performing a plain join.
func TestLayer235JoinChannelForNewsWithoutFeedRejected(t *testing.T) {
	f := newRPCChannelFixture(t)
	owner := f.user(23505, "15550023505", "Owner")
	created, err := f.router.onChannelsCreateChannel(f.userCtx(owner), &tg.ChannelsCreateChannelRequest{
		Title:     "News Source",
		Broadcast: true,
	})
	if err != nil {
		t.Fatalf("create broadcast channel: %v", err)
	}
	channel := created.(*tg.Updates).Chats[0].(*tg.Channel)
	if _, err := f.router.onChannelsJoinChannelForNews(f.userCtx(owner), inputChannel(channel)); !tgerr.Is(err, "NOT_IMPLEMENTED") {
		t.Fatalf("for_news join without feed err = %v, want NOT_IMPLEMENTED", err)
	}
}

// The News-feed policy gate runs before the optional-dependency check: a disabled
// deployment answers ACCESS_DENIED even when the feed store is not wired, instead
// of masking the policy error with NOT_IMPLEMENTED.
func TestLayer235ForNewsGatePrecedesMissingFeed(t *testing.T) {
	r := New(Config{}, Deps{NewsFeed: domain.NewsFeedDisabled}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 42)
	if _, err := r.onChannelsJoinChannelForNews(ctx, &tg.InputChannel{ChannelID: 1, AccessHash: 2}); !tgerr.Is(err, "ACCESS_DENIED") {
		t.Fatalf("for_news on a disabled feed with no store err = %v, want ACCESS_DENIED", err)
	}
}
