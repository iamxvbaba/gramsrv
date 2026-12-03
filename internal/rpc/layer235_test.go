package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"github.com/iamxvbaba/td/tlprofile"
	"go.uber.org/zap/zaptest"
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

// The unimplemented Layer 235 methods are registered but fail closed with a
// scoped error at canonical. The feed methods are implemented (feed.go) and are
// covered by their own tests, so this uses a still-unimplemented method.
func TestLayer235StubsFailClosedAtCanonical(t *testing.T) {
	r := New(Config{}, Deps{}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 7)
	// messages.reportNotSpam is still a scoped fail-closed stub; the bot settings
	// and profile-widget methods below are now implemented and covered separately.
	request := &tg.MessagesReportNotSpamRequest{Peer: &tg.InputPeerSelf{}}
	body := encodeExactLayerRPC(t, tlprofile.ProfileCanonical, request)
	admitted, err := r.AdmitLayer(tlprofile.ProfileCanonical, &body, tlprofile.Limits{})
	if err != nil {
		t.Fatalf("admit canonical %T: %v", request, err)
	}
	if _, _, err := r.DispatchAdmitted(ctx, [8]byte{}, 0, 0, 0, admitted); !tgerr.Is(err, "NOT_IMPLEMENTED") {
		t.Fatalf("dispatch canonical %T err = %v, want NOT_IMPLEMENTED", request, err)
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
