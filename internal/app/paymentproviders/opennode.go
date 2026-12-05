package paymentproviders

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// OpenNode is a Bitcoin/Lightning checkout. Its webhook carries a hashed_order
// field computed as HMAC-SHA256 of the charge id keyed by the API key.
type OpenNode struct {
	apiKey   string
	baseURL  string
	currency string
	client   *http.Client
}

// OpenNodeConfig configures an OpenNode provider.
type OpenNodeConfig struct {
	APIKey     string
	BaseURL    string
	Currency   string
	HTTPClient *http.Client
}

// NewOpenNode builds an OpenNode provider. A blank currency defaults to USD.
func NewOpenNode(cfg OpenNodeConfig) *OpenNode {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = "https://api.opennode.com"
	}
	currency := strings.ToUpper(strings.TrimSpace(cfg.Currency))
	if currency == "" {
		currency = "USD"
	}
	client := cfg.HTTPClient
	if client == nil {
		client = newHTTPClient()
	}
	return &OpenNode{apiKey: cfg.APIKey, baseURL: base, currency: currency, client: client}
}

func (p *OpenNode) ID() string          { return "opennode" }
func (p *OpenNode) DisplayName() string { return "OpenNode" }
func (p *OpenNode) Kind() Kind          { return KindCrypto }
func (p *OpenNode) Currency() string    { return p.currency }

func (p *OpenNode) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	body := map[string]any{
		"amount":      req.Amount,
		"currency":    p.currency,
		"auto_settle": false,
		"order_id":    firstNonEmpty(req.OrderID, req.Token),
	}
	if description := strings.TrimSpace(req.Description); description != "" {
		body["description"] = description
	}
	if req.CallbackURL != "" {
		body["callback_url"] = req.CallbackURL
	}
	if req.ReturnURL != "" {
		body["success_url"] = req.ReturnURL
	}
	header := http.Header{"Content-Type": []string{"application/json"}, "Authorization": []string{p.apiKey}}
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/v1/charges", header, body)
	if err != nil {
		return Charge{}, fmt.Errorf("opennode: create charge: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return Charge{}, fmt.Errorf("opennode: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		Data struct {
			ID                string `json:"id"`
			HostedCheckoutURL string `json:"hosted_checkout_url"`
		} `json:"data"`
		ID                string `json:"id"`
		HostedCheckoutURL string `json:"hosted_checkout_url"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("opennode: decode response: %w", err)
	}
	id := firstNonEmpty(parsed.Data.ID, parsed.ID)
	payURL := firstNonEmpty(parsed.Data.HostedCheckoutURL, parsed.HostedCheckoutURL)
	if id == "" || payURL == "" {
		return Charge{}, fmt.Errorf("opennode: incomplete response: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: id, PayURL: payURL}, nil
}

func (p *OpenNode) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	_ = header
	fields, err := decodeFields(body)
	if err != nil {
		return Callback{}, fmt.Errorf("opennode: decode callback: %w", err)
	}
	id := fields["id"]
	if id == "" {
		return Callback{}, fmt.Errorf("opennode: missing charge id")
	}
	expected := hmacSHA256Hex([]byte(p.apiKey), []byte(id))
	if subtle.ConstantTimeCompare([]byte(expected), []byte(fields["hashed_order"])) != 1 {
		return Callback{}, fmt.Errorf("opennode: invalid signature")
	}
	status := strings.ToLower(strings.TrimSpace(fields["status"]))
	return Callback{
		ProviderPaymentID: id,
		Status:            status,
		Paid:              status == "paid",
	}, nil
}
