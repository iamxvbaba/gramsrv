package paymentproviders

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// CheckoutCom is a global acquirer using Payment Links. The webhook is signed
// with an HMAC-SHA256 of the raw body in the hex-encoded Cko-Signature header.
type CheckoutCom struct {
	secretKey    string
	signatureKey string
	baseURL      string
	currency     string
	client       *http.Client
}

// CheckoutComConfig configures a Checkout.com provider.
type CheckoutComConfig struct {
	SecretKey    string
	SignatureKey string
	BaseURL      string
	Currency     string
	HTTPClient   *http.Client
}

// NewCheckoutCom builds a Checkout.com provider. A blank currency defaults to
// EUR and a blank base URL to production.
func NewCheckoutCom(cfg CheckoutComConfig) *CheckoutCom {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = "https://api.checkout.com"
	}
	currency := strings.ToUpper(strings.TrimSpace(cfg.Currency))
	if currency == "" {
		currency = "EUR"
	}
	signatureKey := strings.TrimSpace(cfg.SignatureKey)
	if signatureKey == "" {
		signatureKey = cfg.SecretKey
	}
	client := cfg.HTTPClient
	if client == nil {
		client = newHTTPClient()
	}
	return &CheckoutCom{secretKey: cfg.SecretKey, signatureKey: signatureKey, baseURL: base, currency: currency, client: client}
}

func (p *CheckoutCom) ID() string          { return "checkoutcom" }
func (p *CheckoutCom) DisplayName() string { return "Checkout.com" }
func (p *CheckoutCom) Kind() Kind          { return KindFiat }
func (p *CheckoutCom) Currency() string    { return p.currency }

func (p *CheckoutCom) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	minor, ok := parseMinor(req.Amount)
	if !ok || minor <= 0 {
		return Charge{}, fmt.Errorf("checkoutcom: invalid amount %q", req.Amount)
	}
	body := map[string]any{
		"amount":    minor,
		"currency":  p.currency,
		"reference": req.Token,
	}
	if description := strings.TrimSpace(req.Description); description != "" {
		body["description"] = description
	}
	if req.ReturnURL != "" {
		body["return_url"] = req.ReturnURL
	}
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/payment-links", headerBearer(p.secretKey), body)
	if err != nil {
		return Charge{}, fmt.Errorf("checkoutcom: create payment link: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return Charge{}, fmt.Errorf("checkoutcom: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		ID    string `json:"id"`
		Ref   string `json:"reference"`
		Links struct {
			Redirect struct {
				Href string `json:"href"`
			} `json:"redirect"`
		} `json:"_links"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("checkoutcom: decode response: %w", err)
	}
	if parsed.Links.Redirect.Href == "" {
		return Charge{}, fmt.Errorf("checkoutcom: incomplete response: %s", snippet(raw))
	}
	// The payment webhook reports our reference, which is the id matched on.
	return Charge{ProviderPaymentID: firstNonEmpty(parsed.Ref, req.Token), PayURL: parsed.Links.Redirect.Href}, nil
}

func (p *CheckoutCom) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	signature := header.Get("Cko-Signature")
	if signature == "" {
		return Callback{}, fmt.Errorf("checkoutcom: missing signature")
	}
	mac := hmac.New(sha256.New, []byte(p.signatureKey))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(strings.ToLower(strings.TrimSpace(signature)))) {
		return Callback{}, fmt.Errorf("checkoutcom: invalid signature")
	}
	var event struct {
		Type string `json:"type"`
		Data struct {
			ID        string      `json:"id"`
			Reference string      `json:"reference"`
			Status    string      `json:"status"`
			Amount    json.Number `json:"amount"`
			Currency  string      `json:"currency"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &event); err != nil {
		return Callback{}, fmt.Errorf("checkoutcom: decode callback: %w", err)
	}
	eventType := strings.ToLower(strings.TrimSpace(event.Type))
	// payment_approved is only an authorization; funds are settled on capture.
	paid := eventType == "payment_captured"
	amount := ""
	if event.Data.Amount != "" {
		if minor, err := event.Data.Amount.Int64(); err == nil {
			amount = formatMinor(event.Data.Currency, minor)
		}
	}
	return Callback{
		ProviderPaymentID: firstNonEmpty(event.Data.Reference, event.Data.ID),
		Status:            eventType,
		Paid:              paid,
		Amount:            amount,
		Currency:          strings.ToUpper(event.Data.Currency),
	}, nil
}
