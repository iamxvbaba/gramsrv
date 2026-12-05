package paymentproviders

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// Square is a US fiat acquirer using Checkout payment links. Webhooks are
// authenticated with an HMAC-SHA256 over the notification URL followed by the
// raw body, delivered base64-encoded in x-square-hmacsha256-signature.
type Square struct {
	accessToken  string
	locationID   string
	signatureKey string
	webhookURL   string
	baseURL      string
	currency     string
	client       *http.Client
}

// SquareConfig configures a Square provider.
type SquareConfig struct {
	AccessToken  string
	LocationID   string
	SignatureKey string
	WebhookURL   string
	BaseURL      string
	Currency     string
	HTTPClient   *http.Client
}

// NewSquare builds a Square provider. A blank currency defaults to USD and a
// blank base URL to production.
func NewSquare(cfg SquareConfig) *Square {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = "https://connect.squareup.com"
	}
	currency := strings.ToUpper(strings.TrimSpace(cfg.Currency))
	if currency == "" {
		currency = "USD"
	}
	client := cfg.HTTPClient
	if client == nil {
		client = newHTTPClient()
	}
	return &Square{
		accessToken: cfg.AccessToken, locationID: cfg.LocationID, signatureKey: cfg.SignatureKey,
		webhookURL: strings.TrimSpace(cfg.WebhookURL), baseURL: base, currency: currency, client: client,
	}
}

func (p *Square) ID() string          { return "square" }
func (p *Square) DisplayName() string { return "Square" }
func (p *Square) Kind() Kind          { return KindFiat }
func (p *Square) Currency() string    { return p.currency }

func (p *Square) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	minor, ok := parseMinor(req.Amount)
	if !ok || minor <= 0 {
		return Charge{}, fmt.Errorf("square: invalid amount %q", req.Amount)
	}
	name := strings.TrimSpace(req.Description)
	if name == "" {
		name = "Purchase"
	}
	orderID := firstNonEmpty(req.OrderID, req.Token)
	body := map[string]any{
		"idempotency_key": req.Token,
		"quick_pay": map[string]any{
			"name":        name,
			"price_money": map[string]any{"amount": minor, "currency": p.currency},
			"location_id": p.locationID,
		},
		"payment_note": orderID,
	}
	if req.ReturnURL != "" {
		body["checkout_options"] = map[string]any{"redirect_url": req.ReturnURL}
	}
	if description := strings.TrimSpace(req.Description); description != "" {
		body["description"] = description
	}
	header := http.Header{"Content-Type": []string{"application/json"}, "Authorization": []string{"Bearer " + p.accessToken}}
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/v2/online-checkout/payment-links", header, body)
	if err != nil {
		return Charge{}, fmt.Errorf("square: create payment link: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return Charge{}, fmt.Errorf("square: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		PaymentLink struct {
			ID      string `json:"id"`
			URL     string `json:"url"`
			OrderID string `json:"order_id"`
		} `json:"payment_link"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("square: decode response: %w", err)
	}
	if parsed.PaymentLink.URL == "" {
		return Charge{}, fmt.Errorf("square: incomplete response: %s", snippet(raw))
	}
	// The payment webhook carries the order id, which is what the service
	// matches on.
	return Charge{ProviderPaymentID: firstNonEmpty(parsed.PaymentLink.OrderID, parsed.PaymentLink.ID), PayURL: parsed.PaymentLink.URL}, nil
}

func (p *Square) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	if p.webhookURL == "" {
		return Callback{}, fmt.Errorf("square: webhook url not configured")
	}
	signature := header.Get("X-Square-Hmacsha256-Signature")
	if signature == "" {
		return Callback{}, fmt.Errorf("square: missing signature")
	}
	mac := hmac.New(sha256.New, []byte(p.signatureKey))
	mac.Write([]byte(p.webhookURL))
	mac.Write(body)
	expected := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(signature)) {
		return Callback{}, fmt.Errorf("square: invalid signature")
	}
	var event struct {
		Type string `json:"type"`
		Data struct {
			Object struct {
				Payment struct {
					ID          string `json:"id"`
					OrderID     string `json:"order_id"`
					Status      string `json:"status"`
					AmountMoney struct {
						Amount   int64  `json:"amount"`
						Currency string `json:"currency"`
					} `json:"amount_money"`
				} `json:"payment"`
			} `json:"object"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &event); err != nil {
		return Callback{}, fmt.Errorf("square: decode callback: %w", err)
	}
	payment := event.Data.Object.Payment
	eventType := strings.ToLower(strings.TrimSpace(event.Type))
	paid := strings.EqualFold(payment.Status, "COMPLETED") &&
		(eventType == "payment.created" || eventType == "payment.updated")
	return Callback{
		ProviderPaymentID: firstNonEmpty(payment.OrderID, payment.ID),
		Status:            strings.ToUpper(payment.Status),
		Paid:              paid,
		Amount:            formatMinor(payment.AmountMoney.Currency, payment.AmountMoney.Amount),
		Currency:          strings.ToUpper(payment.AmountMoney.Currency),
	}, nil
}
