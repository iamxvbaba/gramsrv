package tonconnect

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"telesrv/internal/domain"
)

// Bridge is the minimal HTTP relay a dapp uses to talk to a wallet session:
// it enqueues requests and polls the wallet's answers. It is deliberately
// simple (JSON, no long-polling or SSE); a dapp that can reach this origin can
// run a TON Connect flow. The session id is the capability.
//
// It is not a full TON Connect bridge (no client-scoped topic, no string
// encryption); it is the telesrv-hosted relay for deployments that do not run
// the public bridge.
type Bridge struct {
	service *Service
	log     *zap.Logger
}

// NewBridge returns the bridge handler.
func NewBridge(service *Service, log *zap.Logger) *Bridge {
	if log == nil {
		log = zap.NewNop()
	}
	return &Bridge{service: service, log: log}
}

const maxBridgeBody = domain.MaxTonConnectBodyBytes + 8<<10

func (b *Bridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if b == nil || b.service == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/tonconnect/bridge/message":
		b.enqueue(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/tonconnect/bridge/message":
		b.poll(w, r)
	default:
		http.NotFound(w, r)
	}
}

type bridgeEnqueueRequest struct {
	SessionID    int64  `json:"session_id"`
	AppRequestID string `json:"app_request_id"`
	Body         string `json:"body"` // base64
	Topic        string `json:"topic"`
	TTLSeconds   int    `json:"ttl_seconds"`
}

type bridgeEnqueueResponse struct {
	MsgID int `json:"msg_id"`
}

func (b *Bridge) enqueue(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBridgeBody)
	var req bridgeEnqueueRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	body, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.Body))
	if err != nil || len(body) == 0 {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	ttl := req.TTLSeconds
	if ttl <= 0 || ttl > 600 {
		ttl = 300
	}
	expires := time.Now().Add(time.Duration(ttl) * time.Second)
	request, err := b.service.EnqueueRequest(r.Context(), req.SessionID, req.AppRequestID, body, expires, req.Topic)
	if err != nil {
		b.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, bridgeEnqueueResponse{MsgID: request.MsgID})
}

type bridgeMessage struct {
	MsgID    int    `json:"msg_id"`
	State    string `json:"state"`
	Body     string `json:"body,omitempty"`
	Response string `json:"response,omitempty"`
	TraceID  string `json:"trace_id,omitempty"`
}

type bridgePollResponse struct {
	Messages []bridgeMessage `json:"messages"`
	Next     int             `json:"next"`
}

func (b *Bridge) poll(w http.ResponseWriter, r *http.Request) {
	sessionID, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("session_id")), 10, 64)
	if err != nil || sessionID <= 0 {
		http.Error(w, "invalid session_id", http.StatusBadRequest)
		return
	}
	from, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("from")))
	requests, err := b.service.Requests(r.Context(), sessionID)
	if err != nil {
		b.writeError(w, err)
		return
	}
	out := bridgePollResponse{Messages: []bridgeMessage{}, Next: from}
	for _, request := range requests {
		if request.MsgID <= from {
			continue
		}
		out.Messages = append(out.Messages, bridgeMessage{
			MsgID:    request.MsgID,
			State:    request.State,
			Body:     base64.StdEncoding.EncodeToString(request.Body),
			Response: base64.StdEncoding.EncodeToString(request.Response),
			TraceID:  request.TraceID,
		})
		out.Next = request.MsgID
	}
	writeJSON(w, http.StatusOK, out)
}

func (b *Bridge) writeError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, domain.ErrTonConnectSessionNotFound):
		status = http.StatusNotFound
	case errors.Is(err, domain.ErrTonConnectInputInvalid):
		status = http.StatusBadRequest
	}
	http.Error(w, http.StatusText(status), status)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
