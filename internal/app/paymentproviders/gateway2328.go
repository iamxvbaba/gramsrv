package paymentproviders

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Gateway2328 is the 2328.io crypto checkout. A payment session is created over
// the signed REST API and the payer is redirected to the hosted checkout; the
// signed webhook is HMAC-SHA256 over base64(compact JSON with sign removed).
type Gateway2328 struct {
	projectUUID string
	apiKey      string
	baseURL     string
	currency    string
	toCurrency  string
	network     string
	ttlSeconds  int
	userAgent   string
	client      *http.Client
}

// Gateway2328Config configures a 2328.io provider.
type Gateway2328Config struct {
	ProjectUUID string
	APIKey      string
	BaseURL     string
	Currency    string
	ToCurrency  string
	Network     string
	TTLSeconds  int
	UserAgent   string
	HTTPClient  *http.Client
}

// New2328 builds a 2328.io provider. A blank currency defaults to USD and a
// blank base URL to the production API.
func New2328(cfg Gateway2328Config) *Gateway2328 {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = "https://api.2328.io/api"
	}
	currency := strings.ToUpper(strings.TrimSpace(cfg.Currency))
	if currency == "" {
		currency = "USD"
	}
	ttl := cfg.TTLSeconds
	if ttl == 0 {
		ttl = 3600
	}
	userAgent := strings.TrimSpace(cfg.UserAgent)
	if userAgent == "" {
		userAgent = "gramsrv/1.0 (+https://github.com/iamxvbaba/gramsrv)"
	}
	client := cfg.HTTPClient
	if client == nil {
		client = newHTTPClient()
	}
	return &Gateway2328{
		projectUUID: cfg.ProjectUUID, apiKey: cfg.APIKey, baseURL: base, currency: currency,
		toCurrency: strings.TrimSpace(cfg.ToCurrency), network: strings.TrimSpace(cfg.Network),
		ttlSeconds: ttl, userAgent: userAgent, client: client,
	}
}

func (p *Gateway2328) ID() string          { return "2328" }
func (p *Gateway2328) DisplayName() string { return "Crypto (2328.io)" }
func (p *Gateway2328) Kind() Kind          { return KindCrypto }
func (p *Gateway2328) Currency() string    { return p.currency }

// sign2328 reproduces 2328.io's request and webhook signature:
// hex(HMAC-SHA256(base64(body), api_key)).
func sign2328(body []byte, apiKey string) string {
	encoded := base64.StdEncoding.EncodeToString(body)
	mac := hmac.New(sha256.New, []byte(apiKey))
	mac.Write([]byte(encoded))
	return hex.EncodeToString(mac.Sum(nil))
}

func (p *Gateway2328) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	orderID := strings.TrimSpace(req.OrderID)
	if orderID == "" {
		orderID = req.Token
	}
	body := map[string]any{
		"amount":   req.Amount,
		"currency": p.currency,
		"order_id": orderID,
	}
	if req.CallbackURL != "" {
		body["url_callback"] = req.CallbackURL
	}
	if req.ReturnURL != "" {
		body["url_return"] = req.ReturnURL
	}
	if description := strings.TrimSpace(req.Description); description != "" {
		body["description"] = description
	}
	if p.ttlSeconds > 0 {
		body["ttl_seconds"] = p.ttlSeconds
	}
	if p.toCurrency != "" {
		body["to_currency"] = p.toCurrency
	}
	if p.network != "" {
		body["network"] = p.network
	}
	serialized, err := marshalCompact(body)
	if err != nil {
		return Charge{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/v1/payment", bytes.NewReader([]byte(serialized)))
	if err != nil {
		return Charge{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("project", p.projectUUID)
	httpReq.Header.Set("sign", sign2328([]byte(serialized), p.apiKey))
	httpReq.Header.Set("User-Agent", p.userAgent)
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return Charge{}, fmt.Errorf("2328: create payment: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Charge{}, fmt.Errorf("2328: read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return Charge{}, fmt.Errorf("2328: create status %d: %s", resp.StatusCode, snippet(respBody))
	}
	var parsed struct {
		State  int `json:"state"`
		Result struct {
			UUID      string `json:"uuid"`
			URL       string `json:"url"`
			ExpiresAt string `json:"expires_at"`
		} `json:"result"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return Charge{}, fmt.Errorf("2328: decode response: %w", err)
	}
	if parsed.State != 0 || parsed.Result.UUID == "" || parsed.Result.URL == "" {
		return Charge{}, fmt.Errorf("2328: create rejected: %s", snippet(respBody))
	}
	expiresAt := 0
	if parsed.Result.ExpiresAt != "" {
		if ts, err := time.Parse(time.RFC3339, parsed.Result.ExpiresAt); err == nil {
			expiresAt = int(ts.Unix())
		}
	}
	return Charge{ProviderPaymentID: parsed.Result.UUID, PayURL: parsed.Result.URL, ExpiresAt: expiresAt}, nil
}

func (p *Gateway2328) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	_ = header
	// The signature covers the payload with sign removed, in its original key
	// order, so re-encode from the ordered pairs rather than a map.
	pairs, err := orderedPairs(body)
	if err != nil {
		return Callback{}, fmt.Errorf("2328: decode callback: %w", err)
	}
	var (
		signature string
		kept      = make([]orderedPair, 0, len(pairs))
	)
	for _, pair := range pairs {
		if pair.key == "sign" {
			_ = json.Unmarshal(pair.value, &signature)
			continue
		}
		kept = append(kept, pair)
	}
	if signature == "" {
		return Callback{}, fmt.Errorf("2328: missing signature")
	}
	expected := sign2328([]byte(marshalOrderedPairs(kept)), p.apiKey)
	if !hmac.Equal([]byte(expected), []byte(signature)) {
		return Callback{}, fmt.Errorf("2328: invalid signature")
	}
	var parsed struct {
		UUID          string `json:"uuid"`
		OrderID       string `json:"order_id"`
		Amount        string `json:"amount"`
		Currency      string `json:"currency"`
		PaymentStatus string `json:"payment_status"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Callback{}, fmt.Errorf("2328: decode callback: %w", err)
	}
	status := strings.ToLower(strings.TrimSpace(parsed.PaymentStatus))
	paid := status == "paid" || status == "overpaid"
	return Callback{
		ProviderPaymentID: parsed.UUID,
		Status:            status,
		Paid:              paid,
		Amount:            parsed.Amount,
		Currency:          strings.ToUpper(parsed.Currency),
	}, nil
}
