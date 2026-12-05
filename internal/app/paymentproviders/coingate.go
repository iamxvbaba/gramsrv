package paymentproviders

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// CoinGate is a crypto checkout. Callbacks carry no signature header: a
// per-order token (an HMAC of the order id) is echoed back and the service
// re-reads the authoritative status from the API.
type CoinGate struct {
	apiToken      string
	webhookSecret string
	baseURL       string
	currency      string
	client        *http.Client
}

// CoinGateConfig configures a CoinGate provider.
type CoinGateConfig struct {
	APIToken      string
	WebhookSecret string
	BaseURL       string
	Currency      string
	HTTPClient    *http.Client
}

// NewCoinGate builds a CoinGate provider. A blank currency defaults to USD.
func NewCoinGate(cfg CoinGateConfig) *CoinGate {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = "https://api.coingate.com"
	}
	currency := strings.ToUpper(strings.TrimSpace(cfg.Currency))
	if currency == "" {
		currency = "USD"
	}
	client := cfg.HTTPClient
	if client == nil {
		client = newHTTPClient()
	}
	return &CoinGate{apiToken: cfg.APIToken, webhookSecret: cfg.WebhookSecret, baseURL: base, currency: currency, client: client}
}

func (p *CoinGate) ID() string          { return "coingate" }
func (p *CoinGate) DisplayName() string { return "CoinGate" }
func (p *CoinGate) Kind() Kind          { return KindCrypto }
func (p *CoinGate) Currency() string    { return p.currency }

func (p *CoinGate) orderToken(orderID string) string {
	return hmacSHA256Hex([]byte(p.webhookSecret), []byte(orderID))
}

func (p *CoinGate) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	orderID := firstNonEmpty(req.OrderID, req.Token)
	body := map[string]any{
		"order_id":         orderID,
		"price_amount":     jsonNumberString(req.Amount),
		"price_currency":   p.currency,
		"receive_currency": "DO_NOT_CONVERT",
		"token":            p.orderToken(orderID),
	}
	if req.CallbackURL != "" {
		body["callback_url"] = req.CallbackURL
	}
	if req.ReturnURL != "" {
		body["success_url"] = req.ReturnURL
		body["cancel_url"] = req.ReturnURL
	}
	if description := strings.TrimSpace(req.Description); description != "" {
		body["title"] = description
	}
	header := http.Header{"Content-Type": []string{"application/json"}, "Authorization": []string{"Token " + p.apiToken}}
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/api/v2/orders", header, body)
	if err != nil {
		return Charge{}, fmt.Errorf("coingate: create order: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return Charge{}, fmt.Errorf("coingate: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		ID         json.Number `json:"id"`
		OrderID    string      `json:"order_id"`
		PaymentURL string      `json:"payment_url"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("coingate: decode response: %w", err)
	}
	if parsed.ID == "" || parsed.PaymentURL == "" {
		return Charge{}, fmt.Errorf("coingate: incomplete response: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: parsed.ID.String(), PayURL: parsed.PaymentURL}, nil
}

func (p *CoinGate) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	_ = header
	fields, err := decodeFields(body)
	if err != nil {
		return Callback{}, fmt.Errorf("coingate: decode callback: %w", err)
	}
	orderID := fields["order_id"]
	id := fields["id"]
	if id == "" || orderID == "" {
		return Callback{}, fmt.Errorf("coingate: missing order id")
	}
	expected := p.orderToken(orderID)
	if subtle.ConstantTimeCompare([]byte(expected), []byte(fields["token"])) != 1 {
		return Callback{}, fmt.Errorf("coingate: invalid callback token")
	}
	// The callback is only a trigger; the service re-reads the status below.
	return Callback{ProviderPaymentID: id, Status: strings.ToLower(fields["status"]), Paid: true}, nil
}

// Check re-reads an order's authoritative status from the CoinGate API.
func (p *CoinGate) Check(ctx context.Context, providerPaymentID string) (Callback, error) {
	header := http.Header{"Authorization": []string{"Token " + p.apiToken}}
	status, raw, err := doRequest(ctx, p.client, http.MethodGet, p.baseURL+"/api/v2/orders/"+url.PathEscape(providerPaymentID), header, nil)
	if err != nil {
		return Callback{}, fmt.Errorf("coingate: get order: %w", err)
	}
	if status != http.StatusOK {
		return Callback{}, fmt.Errorf("coingate: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		ID            json.Number `json:"id"`
		Status        string      `json:"status"`
		PriceAmount   json.Number `json:"price_amount"`
		PriceCurrency string      `json:"price_currency"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Callback{}, fmt.Errorf("coingate: decode order: %w", err)
	}
	state := strings.ToLower(strings.TrimSpace(parsed.Status))
	return Callback{
		ProviderPaymentID: parsed.ID.String(),
		Status:            state,
		Paid:              state == "paid",
		Amount:            parsed.PriceAmount.String(),
		Currency:          strings.ToUpper(parsed.PriceCurrency),
	}, nil
}
