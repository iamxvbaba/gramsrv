package tonconnect

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"telesrv/internal/domain"
)

func TestBridgeRelaysRequestsAndResponses(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	session, err := svc.CreateSession(ctx, 1, "dapp-1", "https://dapp.test/manifest.json")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	bridge := NewBridge(svc, nil)

	// Enqueue a dapp request through the bridge.
	payload, _ := json.Marshal(map[string]any{
		"token":          session.Token,
		"dapp_client_id": session.DappClientID,
		"app_request_id": "req-1",
		"body":           base64.StdEncoding.EncodeToString([]byte("send 5 ton")),
	})
	rr := httptest.NewRecorder()
	bridge.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/tonconnect/bridge/message", bytes.NewReader(payload)))
	if rr.Code != http.StatusOK {
		t.Fatalf("enqueue status = %d body=%s", rr.Code, rr.Body.String())
	}
	var enq bridgeEnqueueResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &enq); err != nil || enq.MsgID != 1 {
		t.Fatalf("enqueue response = %+v err=%v", enq, err)
	}

	// The wallet claims and answers it.
	if _, err := svc.ClaimRequest(ctx, 1, session.ID, enq.MsgID, "req-1", nil, false); err != nil {
		t.Fatalf("claim: %v", err)
	}
	if _, err := svc.SubmitResponse(ctx, 1, session.ID, enq.MsgID, []byte("done"), ""); err != nil {
		t.Fatalf("response: %v", err)
	}

	rr = httptest.NewRecorder()
	bridge.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/tonconnect/bridge/message?token="+session.Token+"&dapp_client_id="+session.DappClientID, nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("poll status = %d", rr.Code)
	}
	var poll bridgePollResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &poll); err != nil {
		t.Fatalf("poll decode: %v", err)
	}
	if len(poll.Messages) != 1 || poll.Messages[0].State != domain.TonConnectRequestResponded {
		t.Fatalf("poll = %+v", poll)
	}
	if decoded, _ := base64.StdEncoding.DecodeString(poll.Messages[0].Response); string(decoded) != "done" {
		t.Fatalf("response = %q", poll.Messages[0].Response)
	}
}

func TestBridgeRejectsUnknownSession(t *testing.T) {
	svc := newTestService()
	bridge := NewBridge(svc, nil)
	payload, _ := json.Marshal(map[string]any{"token": "deadbeef", "dapp_client_id": "dapp", "body": base64.StdEncoding.EncodeToString([]byte("x"))})
	rr := httptest.NewRecorder()
	bridge.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/tonconnect/bridge/message", bytes.NewReader(payload)))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rr.Code)
	}
}

// A sequential session id must not work as a capability.
func TestBridgeRejectsNumericSessionID(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()
	session, err := svc.CreateSession(ctx, 1, "dapp-1", "https://dapp.test/manifest.json")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	bridge := NewBridge(svc, nil)
	payload, _ := json.Marshal(map[string]any{"token": strconv.FormatInt(session.ID, 10), "dapp_client_id": session.DappClientID, "body": base64.StdEncoding.EncodeToString([]byte("x"))})
	rr := httptest.NewRecorder()
	bridge.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/tonconnect/bridge/message", bytes.NewReader(payload)))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("numeric session id status = %d, want 404", rr.Code)
	}
}
