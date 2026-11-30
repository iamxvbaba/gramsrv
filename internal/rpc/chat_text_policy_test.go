package rpc

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tgerr"
	"go.uber.org/zap/zaptest"

	"telesrv/internal/domain"
)

func p256Base64SPKI(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(der)
}

func TestClassifyChatText(t *testing.T) {
	spki := p256Base64SPKI(t)
	cases := []struct {
		name string
		text string
		want chatTextVerdict
	}{
		{"plain", "hello, how are you?", chatTextOK},
		{"marker join proof", "please send AliceJoinProof2: abc", chatTextBlocked},
		{"marker welcome", "ALICE_AUTO_WELCOME_V1", chatTextBlocked},
		{"bare key", "peer key " + spki + " thanks", chatTextBlocked},
		{"armored", "-----BEGIN PUBLIC KEY-----\nMFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAE\n-----END PUBLIC KEY-----", chatTextFlagged},
		{"opaque tokens", strings.Repeat("A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r8S9t0 ", 3), chatTextFlagged},
		{"url", "https://example.com/some/very/long/path/that/is/quite/long/indeed/ok?token=abcdefghijklmnopqrstuvwxyz", chatTextOK},
	}
	for _, tc := range cases {
		got, reason := classifyChatText(tc.text)
		if got != tc.want {
			t.Errorf("%s: verdict = %v (%s), want %v", tc.name, got, reason, tc.want)
		}
	}
}

func TestCheckChatTextPolicyModes(t *testing.T) {
	blockedText := "AliceAvatarHello1: hi"

	blockRouter := New(Config{ChatTextPolicy: "block"}, Deps{}, zaptest.NewLogger(t), clock.System)
	if err := blockRouter.checkChatTextPolicy(context.Background(), blockedText); !tgerr.Is(err, "MESSAGE_CONTENT_BLOCKED") {
		t.Fatalf("block mode err = %v, want MESSAGE_CONTENT_BLOCKED", err)
	}
	if err := blockRouter.checkChatTextPolicy(context.Background(), "ordinary message"); err != nil {
		t.Fatalf("block mode ordinary err = %v, want nil", err)
	}

	logRouter := New(Config{ChatTextPolicy: "log"}, Deps{}, zaptest.NewLogger(t), clock.System)
	if err := logRouter.checkChatTextPolicy(context.Background(), blockedText); err != nil {
		t.Fatalf("log mode err = %v, want nil", err)
	}

	offRouter := New(Config{}, Deps{}, zaptest.NewLogger(t), clock.System)
	if err := offRouter.checkChatTextPolicy(context.Background(), blockedText); err != nil {
		t.Fatalf("off mode err = %v, want nil", err)
	}
}

func TestFrozenBanPolicyBlocksAllRPCExceptLogout(t *testing.T) {
	provider := &frozenGateFreezeProvider{items: map[int64]domain.AccountFreeze{
		1001: frozenGateActiveState(1001),
	}}
	router := New(Config{FrozenAccountPolicy: "ban"}, Deps{AccountFreeze: provider}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 1001)

	for _, method := range []string{"messages.getHistory", "messages.sendMessage", "help.getAppConfig"} {
		if err := router.checkFrozenRPC(ctx, method); !tgerr.Is(err, "USER_DEACTIVATED_BAN") {
			t.Errorf("%s: err = %v, want USER_DEACTIVATED_BAN", method, err)
		}
	}
	if err := router.checkFrozenRPC(ctx, "auth.logOut"); err != nil {
		t.Fatalf("auth.logOut err = %v, want nil", err)
	}

	unfrozen := New(Config{FrozenAccountPolicy: "ban"}, Deps{AccountFreeze: provider}, zaptest.NewLogger(t), clock.System)
	if err := unfrozen.checkFrozenRPC(WithUserID(context.Background(), 2002), "messages.sendMessage"); err != nil {
		t.Fatalf("unfrozen user err = %v, want nil", err)
	}
}
