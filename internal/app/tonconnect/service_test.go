package tonconnect

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
	"telesrv/internal/ton"
)

func newTestService() *Service {
	return NewService(WithStore(memory.NewTonConnectStore()))
}

func connectBody(t *testing.T, pub ed25519.PublicKey) []byte {
	t.Helper()
	_, addr, err := ton.WalletEngineAccount(pub, false)
	if err != nil {
		t.Fatalf("account: %v", err)
	}
	body, err := json.Marshal(map[string]any{
		"event": "connect",
		"id":    1,
		"payload": map[string]any{
			"items": []map[string]any{{
				"name":      "ton_addr",
				"address":   addr.String(),
				"network":   "-239",
				"publicKey": hex.EncodeToString(pub),
			}},
		},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return body
}

func TestTonConnectFullSessionLifecycle(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	session, err := svc.CreateSession(ctx, 1, "dapp-1", "https://dapp.test/manifest.json")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if session.ID == 0 || !session.Pending || session.DappClientID != "dapp-1" {
		t.Fatalf("unexpected session %+v", session)
	}

	registered, err := svc.RegisterKey(ctx, 1, session.ID, "client-1")
	if err != nil {
		t.Fatalf("RegisterKey: %v", err)
	}
	if len(registered.Challenge) != domain.TonConnectChallengeBytes {
		t.Fatalf("challenge length = %d", len(registered.Challenge))
	}

	pub, priv, _ := ed25519.GenerateKey(nil)
	answer := ed25519.Sign(priv, registered.Challenge)
	connected, err := svc.SubmitConnectResult(ctx, 1, session.ID, answer, connectBody(t, pub), "", false)
	if err != nil {
		t.Fatalf("SubmitConnectResult: %v", err)
	}
	if connected.Pending || len(connected.PublicKey) != ed25519.PublicKeySize || connected.Address == "" {
		t.Fatalf("connect result not applied: %+v", connected)
	}

	if _, _, err := svc.Pending(ctx, 1, session.ID, ""); err != nil {
		t.Fatalf("Pending: %v", err)
	}

	request, err := svc.EnqueueRequest(ctx, session.ID, session.DappClientID, "req-1", []byte("payload"), time.Now().Add(time.Minute), "topic")
	if err != nil {
		t.Fatalf("EnqueueRequest: %v", err)
	}
	_, pending, err := svc.Pending(ctx, 1, session.ID, "")
	if err != nil || len(pending) != 1 || pending[0].MsgID != request.MsgID {
		t.Fatalf("pending = %+v err=%v", pending, err)
	}

	if _, err := svc.ClaimRequest(ctx, 1, session.ID, request.MsgID, "req-1", answer, false); err != nil {
		t.Fatalf("ClaimRequest: %v", err)
	}
	if _, err := svc.SubmitResponse(ctx, 1, session.ID, request.MsgID, []byte("response"), ""); err != nil {
		t.Fatalf("SubmitResponse: %v", err)
	}
	requests, err := svc.Requests(ctx, session.ID, session.DappClientID)
	if err != nil || len(requests) != 1 || requests[0].State != domain.TonConnectRequestResponded || string(requests[0].Response) != "response" {
		t.Fatalf("requests = %+v err=%v", requests, err)
	}

	// The bridge capability is the unguessable session id, bound to its dapp.
	if _, err := svc.Requests(ctx, 999999999, session.DappClientID); !errors.Is(err, domain.ErrTonConnectSessionNotFound) {
		t.Fatalf("unknown id err = %v", err)
	}
	if _, err := svc.Requests(ctx, session.ID, "other-dapp"); !errors.Is(err, domain.ErrTonConnectSessionNotFound) {
		t.Fatalf("mismatched dapp err = %v", err)
	}

	closed, err := svc.CloseSession(ctx, 1, session.ID, nil)
	if err != nil || !closed.Closed {
		t.Fatalf("CloseSession = %+v err=%v", closed, err)
	}
	if _, err := svc.RegisterKey(ctx, 1, session.ID, "client-2"); !errors.Is(err, domain.ErrTonConnectClosed) {
		t.Fatalf("register on closed session err = %v", err)
	}
}

func TestTonConnectRejectsBadInput(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	if _, err := svc.CreateSession(ctx, 1, "", "https://dapp.test/m.json"); !errors.Is(err, domain.ErrTonConnectInputInvalid) {
		t.Fatalf("empty client id err = %v", err)
	}
	if _, err := svc.CreateSession(ctx, 1, "dapp", "ftp://dapp.test/m.json"); !errors.Is(err, domain.ErrTonConnectManifestInvalid) {
		t.Fatalf("bad manifest err = %v", err)
	}
	session, _ := svc.CreateSession(ctx, 1, "dapp", "https://dapp.test/m.json")
	if _, err := svc.SubmitConnectResult(ctx, 1, session.ID, nil, nil, "", false); !errors.Is(err, domain.ErrTonConnectChallengeInvalid) {
		t.Fatalf("no challenge err = %v", err)
	}
	if _, err := svc.RegisterKey(ctx, 1, 999, "client"); !errors.Is(err, domain.ErrTonConnectSessionNotFound) {
		t.Fatalf("unknown session err = %v", err)
	}
}

func connectedSession(t *testing.T, svc *Service, userID int64) (domain.TonConnectSession, ed25519.PrivateKey) {
	t.Helper()
	ctx := context.Background()
	session, err := svc.CreateSession(ctx, userID, "dapp", "https://dapp.test/manifest.json")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	registered, err := svc.RegisterKey(ctx, userID, session.ID, "client")
	if err != nil {
		t.Fatalf("RegisterKey: %v", err)
	}
	pub, priv, _ := ed25519.GenerateKey(nil)
	if _, err := svc.SubmitConnectResult(ctx, userID, session.ID, ed25519.Sign(priv, registered.Challenge), connectBody(t, pub), "", false); err != nil {
		t.Fatalf("SubmitConnectResult: %v", err)
	}
	stored, found, err := svc.store.Session(ctx, userID, session.ID)
	if err != nil || !found {
		t.Fatalf("reload session: %v", err)
	}
	return stored, priv
}

func TestTonConnectVerifyOAuth(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	session, priv := connectedSession(t, svc, 9)

	verified, err := svc.VerifyOAuth(ctx, 9, session.ID, int(time.Now().Unix()), ed25519.Sign(priv, session.Challenge))
	if err != nil || verified.Address == "" {
		t.Fatalf("VerifyOAuth = %+v err=%v", verified, err)
	}
	// Wrong signature.
	if _, err := svc.VerifyOAuth(ctx, 9, session.ID, int(time.Now().Unix()), bytes.Repeat([]byte{1}, 64)); !errors.Is(err, domain.ErrTonConnectChallengeInvalid) {
		t.Fatalf("wrong signature err = %v", err)
	}
	// Stale proof.
	if _, err := svc.VerifyOAuth(ctx, 9, session.ID, int(time.Now().Add(-time.Hour).Unix()), ed25519.Sign(priv, session.Challenge)); !errors.Is(err, domain.ErrTonConnectChallengeInvalid) {
		t.Fatalf("stale proof err = %v", err)
	}
	// Foreign owner.
	if _, err := svc.VerifyOAuth(ctx, 10, session.ID, int(time.Now().Unix()), ed25519.Sign(priv, session.Challenge)); !errors.Is(err, domain.ErrTonConnectSessionNotFound) {
		t.Fatalf("foreign owner err = %v", err)
	}
}

func TestTonConnectSubmitRejectsForgedSignature(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	session, _ := svc.CreateSession(ctx, 7, "dapp", "https://dapp.test/m.json")
	registered, _ := svc.RegisterKey(ctx, 7, session.ID, "client")
	pub, _, _ := ed25519.GenerateKey(nil)
	// Signature by a different key over the challenge must be refused.
	_, otherPriv, _ := ed25519.GenerateKey(nil)
	forged := ed25519.Sign(otherPriv, registered.Challenge)
	if _, err := svc.SubmitConnectResult(ctx, 7, session.ID, forged, connectBody(t, pub), "", false); !errors.Is(err, domain.ErrTonConnectChallengeInvalid) {
		t.Fatalf("forged signature err = %v", err)
	}
	// A session owned by another user is invisible.
	if _, _, err := svc.Pending(ctx, 8, session.ID, ""); !errors.Is(err, domain.ErrTonConnectSessionNotFound) {
		t.Fatalf("foreign session err = %v", err)
	}
}

// The session id is the bridge capability and a dapp is a web page, so it must
// stay inside Number.MAX_SAFE_INTEGER (2^53-1) or JSON.parse would round it.
func TestNewSessionIDFitsJavaScriptSafeInteger(t *testing.T) {
	const maxSafe = 1<<53 - 1
	seen := map[int64]bool{}
	for i := 0; i < 1000; i++ {
		id, err := newSessionID()
		if err != nil {
			t.Fatalf("newSessionID: %v", err)
		}
		if id <= 0 || id > maxSafe {
			t.Fatalf("id = %d, want 1..%d", id, maxSafe)
		}
		if seen[id] {
			t.Fatalf("duplicate id %d", id)
		}
		seen[id] = true
	}
}

// getPending without a session id resolves by dapp client id; a closed session
// the dapp left behind must not shadow the live one.
func TestPendingPrefersLiveSession(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	closed, err := svc.CreateSession(ctx, 1, "dapp-1", "https://dapp.test/manifest.json")
	if err != nil {
		t.Fatalf("CreateSession(closed): %v", err)
	}
	if _, err := svc.CloseSession(ctx, 1, closed.ID, nil); err != nil {
		t.Fatalf("CloseSession: %v", err)
	}
	live, err := svc.CreateSession(ctx, 1, "dapp-1", "https://dapp.test/manifest.json")
	if err != nil {
		t.Fatalf("CreateSession(live): %v", err)
	}
	session, _, err := svc.Pending(ctx, 1, 0, "dapp-1")
	if err != nil {
		t.Fatalf("Pending: %v", err)
	}
	if session.ID != live.ID || session.Closed {
		t.Fatalf("Pending picked session %d (closed=%v), want live %d", session.ID, session.Closed, live.ID)
	}
}
