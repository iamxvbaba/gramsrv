package rpc

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap/zaptest"

	tonconnectapp "telesrv/internal/app/tonconnect"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
	"telesrv/internal/ton"
)

func newTonConnectRouter(t *testing.T) *Router {
	t.Helper()
	svc := tonconnectapp.NewService(tonconnectapp.WithStore(memory.NewTonConnectStore()))
	return New(Config{}, Deps{Wallet: &walletRPCFixture{links: []domain.WalletLink{{UserID: 42, Address: "EQ-sender"}}}, TonConnect: svc}, zaptest.NewLogger(t), clock.System)
}

func boolResult(t *testing.T, out any) bool {
	t.Helper()
	switch v := out.(type) {
	case bool:
		return v
	case *tg.BoolTrue:
		return true
	case *tg.BoolFalse:
		return false
	default:
		t.Fatalf("unexpected bool result %T", out)
		return false
	}
}

func TestTonConnectRPCFullFlow(t *testing.T) {
	r := newTonConnectRouter(t)

	created := dispatchWallet230(t, r, &tg.WalletTonConnectCreateSessionRequest{DappClientID: "dapp-1", ManifestURL: "https://dapp.test/manifest.json"})
	session, ok := created.(*tg.TonConnectSession)
	if !ok || session.ID == 0 || !session.Pending {
		t.Fatalf("createSession = %#v", created)
	}

	sessions := dispatchWallet230(t, r, &tg.WalletTonConnectGetSessionsRequest{})
	if list, ok := sessions.(*tg.WalletTonConnectSessions); !ok || len(list.Sessions) != 1 {
		t.Fatalf("getSessions = %#v", sessions)
	}

	challengeResult := dispatchWallet230(t, r, &tg.WalletTonConnectRegisterKeyRequest{SessionID: session.ID, ClientID: "client-1"})
	challenge, ok := challengeResult.(*tg.WalletTonConnectChallenge)
	if !ok || len(challenge.Challenge) != domain.TonConnectChallengeBytes {
		t.Fatalf("registerKey = %#v", challengeResult)
	}

	pub, priv, _ := ed25519.GenerateKey(nil)
	_, addr, _ := ton.WalletEngineAccount(pub, false)
	body, _ := json.Marshal(map[string]any{
		"event": "connect", "id": 1,
		"payload": map[string]any{"items": []map[string]any{{
			"name": "ton_addr", "address": addr.String(), "network": "-239", "publicKey": hex.EncodeToString(pub),
		}}},
	})
	answer := ed25519.Sign(priv, challenge.Challenge)
	if got := dispatchWallet230(t, r, &tg.WalletTonConnectSubmitConnectResultRequest{SessionID: session.ID, ChallengeAnswer: answer, Body: body}); !boolResult(t, got) {
		t.Fatalf("submitConnectResult = %#v", got)
	}

	pendingReq := &tg.WalletTonConnectGetPendingRequest{}
	pendingReq.SetSessionID(session.ID)
	pending := dispatchWallet230(t, r, pendingReq)
	wire, ok := pending.(*tg.WalletTonConnectPending)
	if !ok || wire.Session.Pending || wire.Session.ID != session.ID {
		t.Fatalf("getPending = %#v", pending)
	}

	if got := dispatchWallet230(t, r, &tg.WalletTonConnectCloseSessionRequest{SessionID: session.ID}); !boolResult(t, got) {
		t.Fatalf("closeSession = %#v", got)
	}
}

func TestTonConnectRPCUnconfiguredStillRefuses(t *testing.T) {
	r := New(Config{}, Deps{Wallet: &walletRPCFixture{}}, zaptest.NewLogger(t), clock.System)
	if _, err := dispatchWallet230Err(t, r, &tg.WalletTonConnectCreateSessionRequest{DappClientID: "d", ManifestURL: "https://d.test/m.json"}); err == nil {
		t.Fatal("createSession without a backend must refuse")
	}
	sessions := dispatchWallet230(t, r, &tg.WalletTonConnectGetSessionsRequest{})
	if list, ok := sessions.(*tg.WalletTonConnectSessions); !ok || len(list.Sessions) != 0 {
		t.Fatalf("getSessions without backend = %#v", sessions)
	}
}
