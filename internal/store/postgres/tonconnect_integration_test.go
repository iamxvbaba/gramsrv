package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"telesrv/internal/domain"
)

func TestTonConnectStorePostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	store := NewTonConnectStore(pool)
	userID := time.Now().UnixNano()%1_000_000_000 + 5_000_000_000
	otherUser := userID + 1
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM ton_connect_sessions WHERE user_id IN ($1,$2)`, userID, otherUser)
	})

	created, err := store.CreateSession(ctx, domain.TonConnectSession{
		UserID: userID, DappClientID: "dapp-1", Token: "bridge-token-1", Nonce: []byte("nonce"), Pending: true,
		Manifest: domain.TonConnectManifest{URL: "https://dapp.test/m.json", Name: "Dapp"}, Date: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if created.ID == 0 {
		t.Fatal("session id not assigned")
	}

	// The bridge capability resolves by token, with no user check.
	byToken, found, err := store.SessionByToken(ctx, "bridge-token-1")
	if err != nil || !found || byToken.ID != created.ID {
		t.Fatalf("SessionByToken = %+v found=%v err=%v", byToken, found, err)
	}
	if _, found, _ := store.SessionByToken(ctx, "missing-token"); found {
		t.Fatal("unknown token resolved")
	}

	// Ownership is enforced: another user cannot see the session.
	if _, found, err := store.Session(ctx, otherUser, created.ID); err != nil || found {
		t.Fatalf("foreign session found=%v err=%v", found, err)
	}
	loaded, found, err := store.Session(ctx, userID, created.ID)
	if err != nil || !found || loaded.DappClientID != "dapp-1" || loaded.Manifest.Name != "Dapp" {
		t.Fatalf("Session = %+v found=%v err=%v", loaded, found, err)
	}
	list, err := store.Sessions(ctx, userID)
	if err != nil || len(list) != 1 {
		t.Fatalf("Sessions = %+v err=%v", list, err)
	}

	// Key registration and the event counter.
	created.ClientID = "client-1"
	created.Challenge = []byte("challenge")
	if err := store.UpdateSession(ctx, created); err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
	eventID, err := store.NextEventID(ctx, userID, created.ID)
	if err != nil || eventID != 1 {
		t.Fatalf("NextEventID = %d err=%v", eventID, err)
	}
	if _, err := store.NextEventID(ctx, otherUser, created.ID); !errors.Is(err, domain.ErrTonConnectSessionNotFound) {
		t.Fatalf("foreign NextEventID err = %v", err)
	}

	// Request queue.
	request, err := store.EnqueueRequest(ctx, domain.TonConnectRequest{SessionID: created.ID, AppRequestID: "req-1", Body: []byte("body")})
	if err != nil || request.MsgID != 1 || request.State != domain.TonConnectRequestPending {
		t.Fatalf("EnqueueRequest = %+v err=%v", request, err)
	}
	second, err := store.EnqueueRequest(ctx, domain.TonConnectRequest{SessionID: created.ID, AppRequestID: "req-2", Body: []byte("body2")})
	if err != nil || second.MsgID != 2 {
		t.Fatalf("second EnqueueRequest = %+v err=%v", second, err)
	}
	requests, err := store.Requests(ctx, userID, created.ID)
	if err != nil || len(requests) != 2 {
		t.Fatalf("Requests = %+v err=%v", requests, err)
	}
	if _, err := store.Requests(ctx, otherUser, created.ID); !errors.Is(err, domain.ErrTonConnectSessionNotFound) {
		t.Fatalf("foreign Requests err = %v", err)
	}

	claimed, err := store.ClaimRequest(ctx, userID, created.ID, request.MsgID, []byte("answer"), false)
	if err != nil || claimed.State != domain.TonConnectRequestClaimed {
		t.Fatalf("ClaimRequest = %+v err=%v", claimed, err)
	}
	responded, err := store.SubmitResponse(ctx, userID, created.ID, request.MsgID, []byte("response"))
	if err != nil || responded.State != domain.TonConnectRequestResponded || string(responded.Response) != "response" {
		t.Fatalf("SubmitResponse = %+v err=%v", responded, err)
	}
	if _, err := store.ClaimRequest(ctx, userID, created.ID, 999, nil, false); !errors.Is(err, domain.ErrTonConnectRequestNotFound) {
		t.Fatalf("unknown request err = %v", err)
	}

	// A missing session is reported, not created.
	if _, err := store.EnqueueRequest(ctx, domain.TonConnectRequest{SessionID: 99_999_999, Body: []byte("x")}); !errors.Is(err, domain.ErrTonConnectSessionNotFound) {
		t.Fatalf("unknown session enqueue err = %v", err)
	}

	// Deleting the session cascades its requests away.
	if _, err := pool.Exec(ctx, `DELETE FROM ton_connect_sessions WHERE id=$1`, created.ID); err != nil {
		t.Fatalf("delete session: %v", err)
	}
	var remaining int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM ton_connect_requests WHERE session_id=$1`, created.ID).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("requests after cascade = %d err=%v", remaining, err)
	}
}
