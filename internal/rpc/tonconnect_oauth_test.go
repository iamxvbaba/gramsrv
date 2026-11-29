package rpc

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"github.com/iamxvbaba/td/tg"

	tonconnectapp "telesrv/internal/app/tonconnect"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
	"telesrv/internal/ton"
)

// A wallet session that is owned by the user, connected, and opened for the
// login request's own origin may approve the login via TON Connect OAuth.
func TestWalletOAuthAcceptURLAuthSuccess(t *testing.T) {
	f := newTelegramLoginRPCFixture(t)
	auth := f.authorization(t, false)
	pending, err := f.service.RequestByDeepLink(f.ctx, auth.DeepLink)
	if err != nil {
		t.Fatalf("RequestByDeepLink: %v", err)
	}
	origin := pending.Origin
	if origin == "" {
		origin = "https://" + pending.Domain
	}

	svc := tonconnectapp.NewService(tonconnectapp.WithStore(memory.NewTonConnectStore()))
	f.router.deps.TonConnect = svc
	session, err := svc.CreateSession(f.ctx, f.user.ID, "dapp", origin+"/manifest.json")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	registered, err := svc.RegisterKey(f.ctx, f.user.ID, session.ID, "client")
	if err != nil {
		t.Fatalf("RegisterKey: %v", err)
	}
	pub, priv, _ := ed25519.GenerateKey(nil)
	_, addr, _ := ton.WalletEngineAccount(pub, false)
	body, _ := json.Marshal(map[string]any{
		"event": "connect", "id": 1,
		"payload": map[string]any{"items": []map[string]any{{
			"name": "ton_addr", "address": addr.String(), "network": "-239", "publicKey": hex.EncodeToString(pub),
		}}},
	})
	if _, err := svc.SubmitConnectResult(f.ctx, f.user.ID, session.ID, ed25519.Sign(priv, registered.Challenge), body, "", false); err != nil {
		t.Fatalf("SubmitConnectResult: %v", err)
	}

	accept := &tg.MessagesAcceptURLAuthRequest{}
	accept.SetURL(auth.DeepLink)
	accept.SetTonconnectSession(tg.InputTonConnectOauthSession{
		SessionID: session.ID,
		Proof:     tg.WalletOwnershipProof{Timestamp: int(time.Now().Unix()), Signature: ed25519.Sign(priv, registered.Challenge)},
	})
	result, err := f.router.onMessagesAcceptURLAuth(f.ctx, accept)
	if err != nil {
		t.Fatalf("wallet OAuth: %v", err)
	}
	if _, ok := result.(*tg.URLAuthResultAccepted); !ok {
		t.Fatalf("wallet OAuth result = %T, want *tg.URLAuthResultAccepted", result)
	}
	after, err := f.service.RequestByDeepLink(f.ctx, auth.DeepLink)
	if err != nil || after.Status != domain.TelegramLoginRequestApproved || after.AuthorizedUserID != f.user.ID {
		t.Fatalf("request after wallet OAuth = %+v err=%v", after, err)
	}
}

// A session opened for a different dapp origin must not approve the login.
func TestWalletOAuthRejectsForeignOrigin(t *testing.T) {
	f := newTelegramLoginRPCFixture(t)
	auth := f.authorization(t, false)

	svc := tonconnectapp.NewService(tonconnectapp.WithStore(memory.NewTonConnectStore()))
	f.router.deps.TonConnect = svc
	session, err := svc.CreateSession(f.ctx, f.user.ID, "dapp", "https://evil.test/manifest.json")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	registered, _ := svc.RegisterKey(f.ctx, f.user.ID, session.ID, "client")
	pub, priv, _ := ed25519.GenerateKey(nil)
	_, addr, _ := ton.WalletEngineAccount(pub, false)
	body, _ := json.Marshal(map[string]any{
		"event": "connect", "id": 1,
		"payload": map[string]any{"items": []map[string]any{{
			"name": "ton_addr", "address": addr.String(), "network": "-239", "publicKey": hex.EncodeToString(pub),
		}}},
	})
	_, _ = svc.SubmitConnectResult(f.ctx, f.user.ID, session.ID, ed25519.Sign(priv, registered.Challenge), body, "", false)

	accept := &tg.MessagesAcceptURLAuthRequest{}
	accept.SetURL(auth.DeepLink)
	accept.SetTonconnectSession(tg.InputTonConnectOauthSession{
		SessionID: session.ID,
		Proof:     tg.WalletOwnershipProof{Timestamp: int(time.Now().Unix()), Signature: ed25519.Sign(priv, registered.Challenge)},
	})
	if _, err := f.router.onMessagesAcceptURLAuth(f.ctx, accept); err == nil {
		t.Fatal("wallet OAuth from a foreign origin was accepted")
	}
	pending, err := f.service.RequestByDeepLink(f.ctx, auth.DeepLink)
	if err != nil || pending.Status != domain.TelegramLoginRequestPending {
		t.Fatalf("foreign-origin OAuth mutated the request: %+v err=%v", pending, err)
	}
}
