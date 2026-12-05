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

// Layer 234 remains a supported exact profile. The session must admit it and
// never clamp it to an older profile. The canonical-profile assertion itself
// moved to layer236_test.go when the published schema advanced to Layer 236.
func TestLayer234IsSupportedProfile(t *testing.T) {
	profile, ok := tlprofile.ResolveProfile(234)
	if !ok || profile != tlprofile.Profile234 {
		t.Fatalf("ResolveProfile(234) = %d, %v, want Profile234", profile, ok)
	}
	if !isSupportedLayer(234) {
		t.Fatal("isSupportedLayer(234) = false, want true")
	}
}

// Every Layer 234 method must be explicitly registered so a Layer 234 client
// gets a scoped error instead of the unhandled-RPC compatibility trace.
func TestLayer234MethodsRegistered(t *testing.T) {
	r := New(Config{}, Deps{}, zaptest.NewLogger(t), clock.System)
	methods := []tlprofile.SemanticID{
		tlprofile.SemanticMethodAicomposeSetChatStyle,
		tlprofile.SemanticMethodPaymentsBuyStarGiftOnchain,
		tlprofile.SemanticMethodPaymentsCancelStarGiftOnchainSale,
		tlprofile.SemanticMethodPaymentsUpdateStarGiftOnchainPrice,
		tlprofile.SemanticMethodPaymentsSendStarGiftOnchainOffer,
		tlprofile.SemanticMethodPaymentsAcceptStarGiftOnchainOffer,
		tlprofile.SemanticMethodPaymentsDeclineStarGiftOnchainOffer,
		tlprofile.SemanticMethodPaymentsCancelStarGiftOnchainOffer,
		tlprofile.SemanticMethodPaymentsWithdrawStarsRevenueToWallet,
		tlprofile.SemanticMethodMessagesGetTranscriptionModels,
		tlprofile.SemanticMethodMessagesInviteUsersToBot,
	}
	for _, method := range methods {
		if !r.dispatcher.Has(method) {
			t.Fatalf("Layer 234 method %#016x is not registered", uint64(method))
		}
	}
}

// onMessagesGetTranscriptionModels answers with a bounded empty vector, so it
// is implemented rather than stubbed; the dispatch path stays wired.
func TestLayer234GetTranscriptionModelsEmpty(t *testing.T) {
	r := New(Config{}, Deps{}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 7)
	models, err := r.onMessagesGetTranscriptionModels(ctx, &tg.MessagesGetTranscriptionModelsRequest{})
	if err != nil {
		t.Fatalf("handler err = %v", err)
	}
	if models == nil || len(models) != 0 {
		t.Fatalf("models = %#v, want an empty non-nil vector", models)
	}
	if _, method := dispatchExactLayerRPCTest(t, r, ctx, tlprofile.ProfileCanonical, &tg.MessagesGetTranscriptionModelsRequest{}); method != "messages.getTranscriptionModels" {
		t.Fatalf("method = %q", method)
	}
}

// messages.inviteUsersToBot is the one Layer 234 method without a local
// implementation; it must still be registered so a client gets a scoped error
// instead of the compatibility trace. The onchain family has its own validated,
// scoped failure test in layer234_onchain_test.go.
func TestLayer234StubsFailClosedAtCanonical(t *testing.T) {
	r := New(Config{}, Deps{}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 7)
	request := &tg.MessagesInviteUsersToBotRequest{Bot: &tg.InputUserSelf{}, Users: []tg.InputUserClass{&tg.InputUserSelf{}}}
	body := encodeExactLayerRPC(t, tlprofile.ProfileCanonical, request)
	admitted, err := r.AdmitLayer(tlprofile.ProfileCanonical, &body, tlprofile.Limits{})
	if err != nil {
		t.Fatalf("admit canonical %T: %v", request, err)
	}
	if _, _, err := r.DispatchAdmitted(ctx, [8]byte{}, 0, 0, 0, admitted); !tgerr.Is(err, "NOT_IMPLEMENTED") {
		t.Fatalf("dispatch canonical %T err = %v, want NOT_IMPLEMENTED", request, err)
	}
}
