package paymentproviders

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Stripe is a worldwide card acquirer using Stripe Checkout Sessions. Sessions
// are created over Stripe's REST API and confirmed by the `Stripe-Signature`
// webhook, which is HMAC-SHA256 over "<timestamp>.<raw body>".
type Stripe struct {
	secretKey     string
	webhookSecret string
	baseURL       string
	currency      string
	client        *http.Client
}

// StripeConfig configures a Stripe provider.
type StripeConfig struct {
	SecretKey     string
	WebhookSecret string
	BaseURL       string
	Currency      string
	HTTPClient    *http.Client
}

// NewStripe builds a Stripe provider. A blank currency defaults to USD.
func NewStripe(cfg StripeConfig) *Stripe {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = "https://api.stripe.com"
	}
	currency := strings.ToLower(strings.TrimSpace(cfg.Currency))
	if currency == "" {
		currency = "usd"
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	return &Stripe{
		secretKey: cfg.SecretKey, webhookSecret: cfg.WebhookSecret,
		baseURL: base, currency: currency, client: client,
	}
}

func (s *Stripe) ID() string          { return "stripe" }
func (s *Stripe) DisplayName() string { return "Card (Stripe)" }
func (s *Stripe) Kind() Kind          { return KindFiat }
func (s *Stripe) Currency() string    { return strings.ToUpper(s.currency) }

func (s *Stripe) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	minor, ok := parseMinor(req.Amount)
	if !ok || minor <= 0 {
		return Charge{}, fmt.Errorf("stripe: invalid amount %q", req.Amount)
	}
	successURL := req.ReturnURL
	cancelURL := req.ReturnURL
	if successURL == "" {
		successURL = "https://checkout.stripe.com"
		cancelURL = "https://checkout.stripe.com"
	}
	name := req.Description
	if strings.TrimSpace(name) == "" {
		name = "Purchase"
	}
	form := url.Values{}
	form.Set("mode", "payment")
	form.Set("line_items[0][quantity]", "1")
	form.Set("line_items[0][price_data][currency]", s.currency)
	form.Set("line_items[0][price_data][unit_amount]", strconv.FormatInt(minor, 10))
	form.Set("line_items[0][price_data][product_data][name]", name)
	form.Set("success_url", successURL)
	form.Set("cancel_url", cancelURL)
	if req.Token != "" {
		form.Set("client_reference_id", req.Token)
		form.Set("metadata[token]", req.Token)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, s.baseURL+"/v1/checkout/sessions", strings.NewReader(form.Encode()))
	if err != nil {
		return Charge{}, err
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	httpReq.Header.Set("Authorization", "Bearer "+s.secretKey)
	resp, err := s.client.Do(httpReq)
	if err != nil {
		return Charge{}, fmt.Errorf("stripe: create session: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Charge{}, fmt.Errorf("stripe: read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return Charge{}, fmt.Errorf("stripe: create status %d: %s", resp.StatusCode, snippet(body))
	}
	var parsed struct {
		ID        string `json:"id"`
		URL       string `json:"url"`
		ExpiresAt int64  `json:"expires_at"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Charge{}, fmt.Errorf("stripe: decode response: %w", err)
	}
	if parsed.ID == "" || parsed.URL == "" {
		return Charge{}, fmt.Errorf("stripe: incomplete response: %s", snippet(body))
	}
	return Charge{ProviderPaymentID: parsed.ID, PayURL: parsed.URL, ExpiresAt: int(parsed.ExpiresAt)}, nil
}

func (s *Stripe) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	if !verifyStripeSignature(header.Get("Stripe-Signature"), body, s.webhookSecret, time.Now()) {
		return Callback{}, fmt.Errorf("stripe: invalid signature")
	}
	var event struct {
		Type string `json:"type"`
		Data struct {
			Object struct {
				ID          string      `json:"id"`
				PaymentLink string      `json:"payment_link"`
				PaymentStat string      `json:"payment_status"`
				AmountTotal json.Number `json:"amount_total"`
				Currency    string      `json:"currency"`
				Metadata    struct {
					Token string `json:"token"`
				} `json:"metadata"`
			} `json:"object"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &event); err != nil {
		return Callback{}, fmt.Errorf("stripe: decode callback: %w", err)
	}
	// checkout.session.completed can arrive with payment_status=unpaid for
	// asynchronous payment methods; only a paid session (or the subsequent
	// async_payment_succeeded event) has actually settled funds.
	paid := event.Type == "checkout.session.async_payment_succeeded" ||
		(event.Type == "checkout.session.completed" && strings.EqualFold(strings.TrimSpace(event.Data.Object.PaymentStat), "paid"))
	amount := ""
	if event.Data.Object.AmountTotal != "" {
		if minor, err := event.Data.Object.AmountTotal.Int64(); err == nil {
			amount = formatMinor(event.Data.Object.Currency, minor)
		}
	}
	return Callback{
		ProviderPaymentID: event.Data.Object.ID,
		Status:            event.Type,
		Paid:              paid,
		Amount:            amount,
		Currency:          strings.ToUpper(event.Data.Object.Currency),
	}, nil
}

// verifyStripeSignature recomputes the v1 signature over "<t>.<body>" and
// accepts a match within a five-minute clock tolerance.
func verifyStripeSignature(header string, body []byte, secret string, now time.Time) bool {
	if header == "" || secret == "" {
		return false
	}
	var timestamp string
	signatures := make([]string, 0, 2)
	for _, part := range strings.Split(header, ",") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch key {
		case "t":
			timestamp = value
		case "v1":
			signatures = append(signatures, value)
		}
	}
	if timestamp == "" || len(signatures) == 0 {
		return false
	}
	ts, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return false
	}
	if delta := now.Unix() - ts; delta > 300 || delta < -300 {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))
	for _, sig := range signatures {
		if hmac.Equal([]byte(expected), []byte(sig)) {
			return true
		}
	}
	return false
}
