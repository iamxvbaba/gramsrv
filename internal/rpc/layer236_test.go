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

// Layer 236 is the canonical profile of the published schema. The server must
// admit it, keep it as the session default and never clamp it to an older
// profile.
func TestLayer236IsSupportedCanonicalProfile(t *testing.T) {
	profile, ok := tlprofile.ResolveProfile(236)
	if !ok || profile != tlprofile.Profile236 {
		t.Fatalf("ResolveProfile(236) = %d, %v, want Profile236", profile, ok)
	}
	if !isSupportedLayer(236) {
		t.Fatal("isSupportedLayer(236) = false, want true")
	}
	if isSupportedLayer(237) {
		t.Fatal("isSupportedLayer(237) = true, want false for an ungenerated future layer")
	}
	if int(tlprofile.ProfileCanonical) != 236 {
		t.Fatalf("canonical profile = %d, want 236", tlprofile.ProfileCanonical)
	}
	if currentClientLayer != 236 {
		t.Fatalf("currentClientLayer = %d, want 236", currentClientLayer)
	}
}

// Every Layer 236 method must be explicitly registered so a Layer 236 client
// gets a scoped error instead of the unhandled-RPC compatibility trace.
func TestLayer236MethodsRegistered(t *testing.T) {
	r := New(Config{}, Deps{}, zaptest.NewLogger(t), clock.System)
	methods := []tlprofile.SemanticID{
		tlprofile.SemanticMethodWalletGetStakingInfo,
		tlprofile.SemanticMethodWalletStake,
		tlprofile.SemanticMethodWalletUnstake,
		tlprofile.SemanticMethodFeedGetSponsoredMessages,
	}
	for _, method := range methods {
		if !r.dispatcher.Has(method) {
			t.Fatalf("Layer 236 method %#016x is not registered", uint64(method))
		}
	}
}

// feed.getSponsoredMessages answers the empty sponsored-message set, matching
// messages.getSponsoredMessages, so the dispatch path stays wired.
func TestLayer236GetSponsoredMessagesEmpty(t *testing.T) {
	r := New(Config{}, Deps{}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 7)
	result, err := r.onFeedGetSponsoredMessages(ctx, &tg.FeedGetSponsoredMessagesRequest{})
	if err != nil {
		t.Fatalf("handler err = %v", err)
	}
	if _, ok := result.(*tg.MessagesSponsoredMessagesEmpty); !ok {
		t.Fatalf("result = %T, want *tg.MessagesSponsoredMessagesEmpty", result)
	}
}

// The wallet staking family is registered and fails closed with a scoped error
// when no staking backend is wired: a wallet without staking answers
// STAKING_UNAVAILABLE, and a deployment with no wallet at all keeps the
// uniform WALLET_UNAVAILABLE.
func TestLayer236StakingFailsClosedWithoutBackend(t *testing.T) {
	r := New(Config{}, Deps{Wallet: &walletRPCFixture{}}, zaptest.NewLogger(t), clock.System)
	key := [8]byte{1}
	ctx := WithAuthKeyID(WithUserID(context.Background(), 7), key)
	request := &tg.WalletStakeRequest{Amount: 1}
	body := encodeExactLayerRPC(t, tlprofile.ProfileCanonical, request)
	admitted, err := r.AdmitLayer(tlprofile.ProfileCanonical, &body, tlprofile.Limits{})
	if err != nil {
		t.Fatalf("admit canonical %T: %v", request, err)
	}
	if _, _, err := r.DispatchAdmitted(ctx, key, 1, 0, 1, admitted); !tgerr.Is(err, "STAKING_UNAVAILABLE") {
		t.Fatalf("dispatch canonical %T err = %v, want STAKING_UNAVAILABLE", request, err)
	}

	absent := New(Config{}, Deps{}, zaptest.NewLogger(t), clock.System)
	body = encodeExactLayerRPC(t, tlprofile.ProfileCanonical, request)
	admitted, err = absent.AdmitLayer(tlprofile.ProfileCanonical, &body, tlprofile.Limits{})
	if err != nil {
		t.Fatalf("admit canonical %T: %v", request, err)
	}
	if _, _, err := absent.DispatchAdmitted(ctx, key, 1, 0, 1, admitted); !tgerr.Is(err, "WALLET_UNAVAILABLE") {
		t.Fatalf("dispatch canonical %T without wallet err = %v, want WALLET_UNAVAILABLE", request, err)
	}
}
