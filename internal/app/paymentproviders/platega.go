package paymentproviders

import (
	"bytes"
	"context"
	"crypto/hmac"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Platega is a fiat/crypto acquirer that authenticates with a static header
// pair (X-MerchantId / X-Secret) in both directions. A payment method code
// selects SBP, cards, international cards, or crypto.
type Platega struct {
	merchantID string
	secret     string
	baseURL    string
	apiVersion string
	currency   string
	methods    []int
	client     *http.Client
}

// PlategaConfig configures a Platega provider.
type PlategaConfig struct {
	MerchantID string
	Secret     string
	BaseURL    string
	APIVersion string
	Currency   string
	Methods    []int
	HTTPClient *http.Client
}

// NewPlatega builds a Platega provider.
func NewPlatega(cfg PlategaConfig) *Platega {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = "https://app.platega.io"
	}
	// A base URL ending in /v1 or /v2 forces that API version.
	version := strings.ToLower(strings.TrimSpace(cfg.APIVersion))
	for _, suffix := range []string{"/v1", "/v2"} {
		if strings.HasSuffix(strings.ToLower(base), suffix) {
			version = strings.TrimPrefix(suffix, "/")
			base = strings.TrimRight(base[:len(base)-len(suffix)], "/")
			break
		}
	}
	if version != "v2" {
		version = "v1"
	}
	currency := strings.ToUpper(strings.TrimSpace(cfg.Currency))
	if currency == "" {
		currency = "RUB"
	}
	methods := cfg.Methods
	if len(methods) == 0 {
		methods = []int{2}
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &Platega{
		merchantID: cfg.MerchantID, secret: cfg.Secret, baseURL: base,
		apiVersion: version, currency: currency, methods: methods, client: client,
	}
}

func (p *Platega) ID() string          { return "platega" }
func (p *Platega) DisplayName() string { return "Platega" }
func (p *Platega) Kind() Kind          { return KindFiat }
func (p *Platega) Currency() string    { return p.currency }

func (p *Platega) processURL() string {
	if p.apiVersion == "v2" {
		return p.baseURL + "/v2/transaction/process"
	}
	return p.baseURL + "/transaction/process"
}

func (p *Platega) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	method := 2
	if len(p.methods) > 0 {
		method = p.methods[0]
	}
	method = normalizePlategaMethod(method)
	body := map[string]any{
		"paymentMethod": method,
		"paymentDetails": map[string]any{
			"amount":   plategaAmount(req.Amount),
			"currency": req.Currency,
		},
		"payload": "telesrv:" + req.Token,
	}
	if req.Description != "" {
		body["description"] = req.Description
	}
	if req.ReturnURL != "" {
		body["return"] = req.ReturnURL
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return Charge{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.processURL(), bytes.NewReader(raw))
	if err != nil {
		return Charge{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-MerchantId", p.merchantID)
	httpReq.Header.Set("X-Secret", p.secret)
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return Charge{}, fmt.Errorf("platega: process: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Charge{}, fmt.Errorf("platega: read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return Charge{}, fmt.Errorf("platega: process status %d: %s", resp.StatusCode, snippet(respBody))
	}
	var parsed struct {
		TransactionID string `json:"transactionId"`
		ID            string `json:"id"`
		Redirect      string `json:"redirect"`
		URL           string `json:"url"`
		Status        string `json:"status"`
		ExpiresIn     string `json:"expiresIn"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return Charge{}, fmt.Errorf("platega: decode response: %w", err)
	}
	id := firstNonEmpty(parsed.TransactionID, parsed.ID)
	payURL := firstNonEmpty(parsed.Redirect, parsed.URL)
	if id == "" || payURL == "" {
		return Charge{}, fmt.Errorf("platega: incomplete response: %s", snippet(respBody))
	}
	return Charge{
		ProviderPaymentID: id,
		PayURL:            payURL,
		ExpiresAt:         parsePlategaExpiresIn(parsed.ExpiresIn),
	}, nil
}

func (p *Platega) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	merchantID := header.Get("X-MerchantId")
	secret := header.Get("X-Secret")
	if !hmac.Equal([]byte(merchantID), []byte(p.merchantID)) || !hmac.Equal([]byte(secret), []byte(p.secret)) ||
		p.merchantID == "" || p.secret == "" {
		return Callback{}, fmt.Errorf("platega: invalid merchant credentials")
	}
	if len(bytes.TrimSpace(body)) == 0 {
		// A metadata-only verification ping carries no payment.
		return Callback{}, nil
	}
	var parsed struct {
		ID            string `json:"id"`
		TransactionID string `json:"transactionId"`
		Status        string `json:"status"`
		Amount        any    `json:"amount"`
		Currency      string `json:"currency"`
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&parsed); err != nil {
		return Callback{}, fmt.Errorf("platega: decode callback: %w", err)
	}
	status := strings.ToUpper(strings.TrimSpace(parsed.Status))
	return Callback{
		ProviderPaymentID: firstNonEmpty(parsed.ID, parsed.TransactionID),
		Status:            status,
		Paid:              status == "CONFIRMED",
		Amount:            anyString(parsed.Amount),
		Currency:          strings.ToUpper(strings.TrimSpace(parsed.Currency)),
	}, nil
}

// normalizePlategaMethod clamps a configured method to the known set; unknown
// codes fall back to SBP (2) rather than being sent through.
func normalizePlategaMethod(method int) int {
	switch method {
	case 2, 11, 12, 13:
		return method
	default:
		return 2
	}
}

func plategaAmount(decimal string) json.Number {
	if decimal == "" {
		return json.Number("0")
	}
	return json.Number(decimal)
}

func parsePlategaExpiresIn(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if d, err := time.ParseDuration(raw + "s"); err == nil {
		return int(time.Now().Unix() + int64(d.Seconds()))
	}
	// Handle HH:MM:SS.
	var h, m, s int
	if _, err := fmt.Sscanf(raw, "%d:%d:%d", &h, &m, &s); err == nil {
		return int(time.Now().Unix()) + h*3600 + m*60 + s
	}
	return 0
}
