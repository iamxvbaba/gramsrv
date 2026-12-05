package paymentproviders

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// NowPayments is a crypto checkout. Its IPN is signed with HMAC-SHA512 over the
// body re-serialized with the top-level keys sorted, delivered in the
// x-nowpayments-sig header.
type NowPayments struct {
	apiKey    string
	ipnSecret string
	baseURL   string
	currency  string
	client    *http.Client
}

// NowPaymentsConfig configures a NOWPayments provider.
type NowPaymentsConfig struct {
	APIKey     string
	IPNSecret  string
	BaseURL    string
	Currency   string
	HTTPClient *http.Client
}

// NewNowPayments builds a NOWPayments provider. A blank currency defaults to USD.
func NewNowPayments(cfg NowPaymentsConfig) *NowPayments {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = "https://api.nowpayments.io"
	}
	currency := strings.ToUpper(strings.TrimSpace(cfg.Currency))
	if currency == "" {
		currency = "USD"
	}
	client := cfg.HTTPClient
	if client == nil {
		client = newHTTPClient()
	}
	return &NowPayments{apiKey: cfg.APIKey, ipnSecret: cfg.IPNSecret, baseURL: base, currency: currency, client: client}
}

func (p *NowPayments) ID() string          { return "nowpayments" }
func (p *NowPayments) DisplayName() string { return "NOWPayments" }
func (p *NowPayments) Kind() Kind          { return KindCrypto }
func (p *NowPayments) Currency() string    { return p.currency }

func (p *NowPayments) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	body := map[string]any{
		"price_amount":   jsonNumberString(req.Amount),
		"price_currency": p.currency,
		"order_id":       firstNonEmpty(req.OrderID, req.Token),
	}
	if description := strings.TrimSpace(req.Description); description != "" {
		body["order_description"] = description
	}
	if req.CallbackURL != "" {
		body["ipn_callback_url"] = req.CallbackURL
	}
	if req.ReturnURL != "" {
		body["success_url"] = req.ReturnURL
		body["cancel_url"] = req.ReturnURL
	}
	header := http.Header{"Content-Type": []string{"application/json"}, "x-api-key": []string{p.apiKey}}
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/v1/invoice", header, body)
	if err != nil {
		return Charge{}, fmt.Errorf("nowpayments: create invoice: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return Charge{}, fmt.Errorf("nowpayments: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		ID         json.Number `json:"id"`
		InvoiceURL string      `json:"invoice_url"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("nowpayments: decode response: %w", err)
	}
	if parsed.ID == "" || parsed.InvoiceURL == "" {
		return Charge{}, fmt.Errorf("nowpayments: incomplete response: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: parsed.ID.String(), PayURL: parsed.InvoiceURL}, nil
}

func (p *NowPayments) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	signature := header.Get("X-Nowpayments-Sig")
	if signature == "" {
		return Callback{}, fmt.Errorf("nowpayments: missing signature")
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return Callback{}, fmt.Errorf("nowpayments: decode callback: %w", err)
	}
	// encoding/json marshals a map with its keys sorted, matching the gateway's
	// documented JSON.stringify(params, Object.keys(params).sort()).
	sorted, err := marshalCompact(payload)
	if err != nil {
		return Callback{}, fmt.Errorf("nowpayments: re-encode callback: %w", err)
	}
	expected := hmacSHA512Hex([]byte(p.ipnSecret), []byte(sorted))
	if !hmac.Equal([]byte(expected), []byte(signature)) {
		return Callback{}, fmt.Errorf("nowpayments: invalid signature")
	}
	status := strings.ToLower(strings.TrimSpace(asString(payload["payment_status"])))
	return Callback{
		ProviderPaymentID: asString(payload["invoice_id"]),
		Status:            status,
		Paid:              status == "finished",
		Amount:            asString(payload["price_amount"]),
		Currency:          strings.ToUpper(asString(payload["price_currency"])),
	}, nil
}

// asString renders a decoded JSON scalar as a string.
func asString(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case json.Number:
		return typed.String()
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(typed)
	default:
		return fmt.Sprint(typed)
	}
}
