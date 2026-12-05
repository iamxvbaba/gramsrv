package paymentproviders

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Mollie is a European PSP covering iDEAL, cards, SEPA and more. Its classic
// webhook is unsigned and carries only the payment id, so the authoritative
// status is always re-read from the API (StatusChecker), matching the service's
// trusted pattern for unsigned callbacks.
type Mollie struct {
	apiKey   string
	baseURL  string
	currency string
	client   *http.Client
}

// MollieConfig configures a Mollie provider.
type MollieConfig struct {
	APIKey     string
	BaseURL    string
	Currency   string
	HTTPClient *http.Client
}

// NewMollie builds a Mollie provider. A blank currency defaults to EUR and a
// blank base URL to the production API.
func NewMollie(cfg MollieConfig) *Mollie {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = "https://api.mollie.com"
	}
	currency := strings.ToUpper(strings.TrimSpace(cfg.Currency))
	if currency == "" {
		currency = "EUR"
	}
	client := cfg.HTTPClient
	if client == nil {
		client = newHTTPClient()
	}
	return &Mollie{apiKey: cfg.APIKey, baseURL: base, currency: currency, client: client}
}

func (p *Mollie) ID() string          { return "mollie" }
func (p *Mollie) DisplayName() string { return "Mollie" }
func (p *Mollie) Kind() Kind          { return KindFiat }
func (p *Mollie) Currency() string    { return p.currency }

func (p *Mollie) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	description := strings.TrimSpace(req.Description)
	if description == "" {
		description = "Purchase"
	}
	body := map[string]any{
		"amount":      map[string]any{"currency": p.currency, "value": req.Amount},
		"description": description,
		"metadata":    map[string]any{"token": req.Token},
	}
	if req.ReturnURL != "" {
		body["redirectUrl"] = req.ReturnURL
	}
	if req.CallbackURL != "" {
		body["webhookUrl"] = req.CallbackURL
	}
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/v2/payments", headerBearer(p.apiKey), body)
	if err != nil {
		return Charge{}, fmt.Errorf("mollie: create payment: %w", err)
	}
	if status != http.StatusCreated && status != http.StatusOK {
		return Charge{}, fmt.Errorf("mollie: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		ID    string `json:"id"`
		Links struct {
			Checkout struct {
				Href string `json:"href"`
			} `json:"checkout"`
		} `json:"_links"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("mollie: decode response: %w", err)
	}
	if parsed.ID == "" || parsed.Links.Checkout.Href == "" {
		return Charge{}, fmt.Errorf("mollie: incomplete response: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: parsed.ID, PayURL: parsed.Links.Checkout.Href}, nil
}

func (p *Mollie) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	_ = header
	values, err := url.ParseQuery(string(body))
	if err != nil {
		return Callback{}, fmt.Errorf("mollie: decode callback: %w", err)
	}
	id := values.Get("id")
	if id == "" {
		return Callback{}, fmt.Errorf("mollie: missing payment id")
	}
	// The callback is a trigger only; the service re-reads the status below.
	return Callback{ProviderPaymentID: id, Paid: true}, nil
}

// Check re-reads a payment's authoritative status from the Mollie API.
func (p *Mollie) Check(ctx context.Context, providerPaymentID string) (Callback, error) {
	status, raw, err := doRequest(ctx, p.client, http.MethodGet, p.baseURL+"/v2/payments/"+url.PathEscape(providerPaymentID), headerBearer(p.apiKey), nil)
	if err != nil {
		return Callback{}, fmt.Errorf("mollie: get payment: %w", err)
	}
	if status != http.StatusOK {
		return Callback{}, fmt.Errorf("mollie: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Amount struct {
			Value    string `json:"value"`
			Currency string `json:"currency"`
		} `json:"amount"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Callback{}, fmt.Errorf("mollie: decode payment: %w", err)
	}
	state := strings.ToLower(strings.TrimSpace(parsed.Status))
	return Callback{
		ProviderPaymentID: parsed.ID,
		Status:            state,
		Paid:              state == "paid",
		Amount:            parsed.Amount.Value,
		Currency:          strings.ToUpper(parsed.Amount.Currency),
	}, nil
}
