package serverless

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"telesrv/internal/safehttp"
)

// defaultMaxFetchBytes caps an outbound response body, matching the platform's
// 30 MB response limit.
const defaultMaxFetchBytes = 30 << 20

// APICaller proxies Bot API methods for the runtime. The production server
// implements it over the in-process Bot API gateway; it is optional.
type APICaller interface {
	Call(ctx context.Context, app App, method string, params json.RawMessage) (json.RawMessage, error)
}

// BotAPIProxy answers sdk.api calls by invoking the in-process Bot API HTTP
// handler with the bot's own token, so every method and its argument parsing are
// reused exactly. It returns the Bot API envelope ({ok, result} or
// {ok:false, description, error_code}); the runtime turns a failure into a
// BotApiError.
type BotAPIProxy struct {
	Handler http.Handler
	// Token resolves a bot's API token (botID:secret) for the given app.
	Token func(ctx context.Context, botID int64) (string, error)
}

// Call implements APICaller.
func (p *BotAPIProxy) Call(ctx context.Context, app App, method string, params json.RawMessage) (json.RawMessage, error) {
	if p.Handler == nil || p.Token == nil {
		return nil, ErrHostUnavailable
	}
	token, err := p.Token(ctx, app.BotID)
	if err != nil {
		return nil, err
	}
	body := params
	if len(bytes.TrimSpace(body)) == 0 {
		body = []byte("{}")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/bot"+token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	recorder := newResponseRecorder()
	p.Handler.ServeHTTP(recorder, req)
	return recorder.envelope(), nil
}

// responseRecorder captures an in-process HTTP response.
type responseRecorder struct {
	header http.Header
	status int
	buf    bytes.Buffer
}

func newResponseRecorder() *responseRecorder {
	return &responseRecorder{header: make(http.Header)}
}

func (r *responseRecorder) Header() http.Header { return r.header }

func (r *responseRecorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
}

func (r *responseRecorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.buf.Write(p)
}

func (r *responseRecorder) envelope() json.RawMessage {
	data := r.buf.Bytes()
	if len(data) == 0 {
		return json.RawMessage(`{"ok":false,"description":"empty Bot API response","error_code":500}`)
	}
	out := make(json.RawMessage, len(data))
	copy(out, data)
	return out
}

// RuntimeHost is the production Host: it serves sdk.db from a per-app SQLite
// database, sdk.fetch over a safe egress client, and sdk.api through an optional
// APICaller.
type RuntimeHost struct {
	UnavailableHost
	DB               *Database
	Client           *http.Client
	API              APICaller
	MaxResponseBytes int64
}

// NewEgressClient returns an http.Client that resolves and pins public
// addresses, refuses redirects (an SSRF pivot), and bounds the request time.
func NewEgressClient() *http.Client {
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           safehttp.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// DBCall implements Host.
func (h *RuntimeHost) DBCall(ctx context.Context, app App, payload json.RawMessage) (json.RawMessage, error) {
	if h.DB == nil {
		return nil, ErrHostUnavailable
	}
	return h.DB.Execute(ctx, app, payload)
}

// APICall implements Host.
func (h *RuntimeHost) APICall(ctx context.Context, app App, method string, params json.RawMessage) (json.RawMessage, error) {
	if h.API == nil {
		return nil, ErrHostUnavailable
	}
	return h.API.Call(ctx, app, method, params)
}

type fetchInit struct {
	Method  string            `json:"method"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"`
}

// Fetch implements Host. It returns the Response-like shape the runtime wraps.
func (h *RuntimeHost) Fetch(ctx context.Context, _ App, rawURL string, initRaw json.RawMessage) (json.RawMessage, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, errors.New("serverless: fetch requires an http(s) URL")
	}
	var init fetchInit
	if len(initRaw) > 0 && string(initRaw) != "null" {
		_ = json.Unmarshal(initRaw, &init)
	}
	method := strings.ToUpper(strings.TrimSpace(init.Method))
	if method == "" {
		method = http.MethodGet
	}
	var body io.Reader
	if init.Body != "" {
		body = strings.NewReader(init.Body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return nil, err
	}
	for key, value := range init.Headers {
		req.Header.Set(key, value)
	}
	client := h.Client
	if client == nil {
		client = NewEgressClient()
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	limit := h.MaxResponseBytes
	if limit <= 0 {
		limit = defaultMaxFetchBytes
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, err
	}
	headers := make(map[string]string, len(resp.Header))
	for key := range resp.Header {
		headers[key] = resp.Header.Get(key)
	}
	return json.Marshal(map[string]any{
		"ok":         resp.StatusCode >= 200 && resp.StatusCode < 300,
		"status":     resp.StatusCode,
		"statusText": resp.Status,
		"headers":    headers,
		"body":       string(data),
	})
}
