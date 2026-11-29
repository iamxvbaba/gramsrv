package wallet

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"telesrv/internal/domain"
	"telesrv/internal/ton"
)

// ErrStreamUnavailable reports that the wallet transaction stream is not
// configured (no chain or no public base URL).
var ErrStreamUnavailable = errors.New("wallet stream is not configured")

// Stream timing. The token lives long enough to open the connection; the
// connection itself is bounded so a forgotten client cannot pin a goroutine.
const (
	streamTokenTTL      = 10 * time.Minute
	defaultStreamPoll   = 3 * time.Second
	defaultStreamKeep   = 15 * time.Second
	defaultStreamMaxDur = 10 * time.Minute
)

type streamToken struct {
	userID  int64
	address string
	expires time.Time
}

// IssueStreamURL returns a short-lived URL the client opens to receive wallet
// account-state updates, bound to the account's own wallet address.
func (s *Service) IssueStreamURL(ctx context.Context, userID int64, baseURL string) (string, int, error) {
	if s == nil || s.store == nil || s.chain == nil || userID <= 0 || strings.TrimSpace(baseURL) == "" {
		return "", 0, ErrStreamUnavailable
	}
	links, err := s.store.WalletLinks(ctx, []int64{userID})
	if err != nil {
		return "", 0, err
	}
	if len(links) == 0 {
		return "", 0, domain.ErrWalletProofInvalid
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", 0, err
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	expires := s.now().Add(streamTokenTTL)
	s.streamMu.Lock()
	if s.streamTokens == nil {
		s.streamTokens = map[string]streamToken{}
	}
	for key, token := range s.streamTokens {
		if !s.now().Before(token.expires) {
			delete(s.streamTokens, key)
		}
	}
	s.streamTokens[encoded] = streamToken{userID: userID, address: links[0].Address, expires: expires}
	s.streamMu.Unlock()
	return strings.TrimRight(baseURL, "/") + "/wallet/stream?token=" + encoded, int(expires.Unix()), nil
}

func (s *Service) streamToken(token string) (streamToken, bool) {
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	entry, ok := s.streamTokens[token]
	if !ok {
		return streamToken{}, false
	}
	if !s.now().Before(entry.expires) {
		delete(s.streamTokens, token)
		return streamToken{}, false
	}
	return entry, true
}

// StreamHandler serves the SSE wallet stream. It implements the TON Center
// Streaming API subscription shape for account_state_change events: the client
// POSTs a subscription and receives account-state updates for the wallet bound
// to the URL token. Transaction/action/trace enrichment needs an API-v3 indexer
// and is not emitted.
type StreamHandler struct {
	service      *Service
	pollInterval time.Duration
	keepAlive    time.Duration
	maxDuration  time.Duration
	mountPath    string
}

var _ http.Handler = (*StreamHandler)(nil)

// NewStreamHandler wires the SSE handler.
func NewStreamHandler(service *Service, mountPath string) *StreamHandler {
	return &StreamHandler{
		service: service, pollInterval: defaultStreamPoll, keepAlive: defaultStreamKeep,
		maxDuration: defaultStreamMaxDur, mountPath: mountPath,
	}
}

func (h *StreamHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.service == nil {
		http.NotFound(w, r)
		return
	}
	if h.mountPath != "" && r.URL.Path != h.mountPath {
		http.NotFound(w, r)
		return
	}
	entry, ok := h.service.streamToken(strings.TrimSpace(r.URL.Query().Get("token")))
	if !ok {
		http.Error(w, "invalid stream token", http.StatusUnauthorized)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), h.maxDuration)
	defer cancel()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	writeSSE(w, map[string]any{"status": "subscribed"})
	flusher.Flush()

	address := entry.address
	var (
		lastBalance int64
		lastActive  bool
		have        bool
	)
	if acc, err := h.service.chain.Account(ctx, address); err == nil {
		lastBalance, lastActive, have = acc.BalanceNanoton, acc.Active, true
	}

	poll := time.NewTicker(h.pollInterval)
	defer poll.Stop()
	keep := time.NewTicker(h.keepAlive)
	defer keep.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-keep.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		case <-poll.C:
			acc, err := h.service.chain.Account(ctx, address)
			if err != nil {
				continue
			}
			if have && acc.BalanceNanoton == lastBalance && acc.Active == lastActive {
				continue
			}
			lastBalance, lastActive, have = acc.BalanceNanoton, acc.Active, true
			writeSSE(w, accountStateChangeEvent(address, acc))
			flusher.Flush()
		}
	}
}

func accountStateChangeEvent(address string, acc ton.Account) map[string]any {
	status := "uninit"
	if acc.Active {
		status = "active"
	}
	raw := address
	if parsed, err := ton.ParseAddress(address); err == nil {
		raw = parsed.StringRaw()
	}
	return map[string]any{
		"type":     "account_state_change",
		"finality": "finalized",
		"account":  raw,
		"state": map[string]any{
			"balance":        fmt.Sprintf("%d", acc.BalanceNanoton),
			"account_status": status,
		},
	}
}

func writeSSE(w http.ResponseWriter, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
}
