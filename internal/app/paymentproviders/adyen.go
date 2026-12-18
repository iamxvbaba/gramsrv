package paymentproviders

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// Adyen is a global acquirer. Pay by Link creates a hosted payment page;
// AUTHORISATION reports the reservation outcome and CAPTURE reports settlement,
// authenticated with an HMAC-SHA256 signature over a fixed subset of the
// notification fields.
type Adyen struct {
	apiKey          string
	merchantAccount string
	hmacKey         []byte
	baseURL         string
	currency        string
	client          *http.Client
}

// AdyenConfig configures an Adyen provider.
type AdyenConfig struct {
	APIKey          string
	MerchantAccount string
	HMACKey         string
	BaseURL         string
	Currency        string
	HTTPClient      *http.Client
}

// NewAdyen builds an Adyen provider. The base URL defaults to the test Pay by
// Link endpoint; a live account must point it at its own prefix (for example
// https://<prefix>-checkout-live.adyenpayments.com/checkout/v71).
func NewAdyen(cfg AdyenConfig) *Adyen {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = "https://checkout-test.adyen.com/v71"
	}
	currency := strings.ToUpper(strings.TrimSpace(cfg.Currency))
	if currency == "" {
		currency = "EUR"
	}
	// The Customer Area shows the HMAC key as hex; fall back to the raw bytes
	// when it is not valid hex so a raw key still works.
	key := []byte(strings.TrimSpace(cfg.HMACKey))
	if decoded, err := hex.DecodeString(strings.TrimSpace(cfg.HMACKey)); err == nil && len(decoded) > 0 {
		key = decoded
	}
	client := cfg.HTTPClient
	if client == nil {
		client = newHTTPClient()
	}
	return &Adyen{
		apiKey: cfg.APIKey, merchantAccount: cfg.MerchantAccount, hmacKey: key,
		baseURL: base, currency: currency, client: client,
	}
}

func (p *Adyen) ID() string          { return "adyen" }
func (p *Adyen) DisplayName() string { return "Adyen" }
func (p *Adyen) Kind() Kind          { return KindFiat }
func (p *Adyen) Currency() string    { return p.currency }

func (p *Adyen) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	minor, ok := parseMinor(req.Amount)
	if !ok || minor <= 0 {
		return Charge{}, fmt.Errorf("adyen: invalid amount %q", req.Amount)
	}
	body := map[string]any{
		"merchantAccount": p.merchantAccount,
		"reference":       req.Token,
		"amount":          map[string]any{"currency": p.currency, "value": minor},
	}
	if description := strings.TrimSpace(req.Description); description != "" {
		body["description"] = description
	}
	if req.ReturnURL != "" {
		body["returnUrl"] = req.ReturnURL
	}
	header := http.Header{"Content-Type": []string{"application/json"}, "X-API-Key": []string{p.apiKey}, "Idempotency-Key": []string{req.Token}}
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/paymentLinks", header, body)
	if err != nil {
		return Charge{}, fmt.Errorf("adyen: create payment link: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return Charge{}, fmt.Errorf("adyen: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		ID        string `json:"id"`
		URL       string `json:"url"`
		ExpiresAt string `json:"expiresAt"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("adyen: decode response: %w", err)
	}
	if parsed.ID == "" || parsed.URL == "" {
		return Charge{}, fmt.Errorf("adyen: incomplete response: %s", snippet(raw))
	}
	// Adyen webhooks echo our reference as merchantReference, so it is the id
	// the service matches on.
	return Charge{ProviderPaymentID: req.Token, PayURL: parsed.URL}, nil
}

type adyenNotificationItem struct {
	PspReference        string          `json:"pspReference"`
	OriginalReference   string          `json:"originalReference"`
	MerchantAccountCode string          `json:"merchantAccountCode"`
	MerchantReference   string          `json:"merchantReference"`
	EventCode           string          `json:"eventCode"`
	Success             json.RawMessage `json:"success"`
	Amount              struct {
		Value    int    `json:"value"`
		Currency string `json:"currency"`
	} `json:"amount"`
	AdditionalData struct {
		HMACSignature string `json:"hmacSignature"`
		PaymentLinkID string `json:"paymentLinkId"`
	} `json:"additionalData"`
}

func (p *Adyen) verifyNotificationItem(item adyenNotificationItem) (Callback, error) {
	payload := strings.Join([]string{
		item.PspReference, item.OriginalReference, item.MerchantAccountCode,
		item.MerchantReference, fmt.Sprintf("%d", item.Amount.Value), item.Amount.Currency,
		item.EventCode, adyenBool(item.Success),
	}, ":")
	mac := hmac.New(sha256.New, p.hmacKey)
	mac.Write([]byte(payload))
	expected := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(item.AdditionalData.HMACSignature)) {
		return Callback{}, fmt.Errorf("adyen: invalid signature")
	}
	success := adyenBool(item.Success) == "true"
	status := strings.ToUpper(strings.TrimSpace(item.EventCode))
	// AUTHORISATION only reserves funds; settlement requires CAPTURE.
	paid := success && status == "CAPTURE"
	// Create stored our reference as the provider id, and Adyen echoes it as
	// merchantReference in every notification.
	return Callback{
		ProviderPaymentID: item.MerchantReference,
		Status:            status,
		Paid:              paid,
		Amount:            formatMinor(item.Amount.Currency, int64(item.Amount.Value)),
		Currency:          strings.ToUpper(item.Amount.Currency),
	}, nil
}

func (p *Adyen) VerifyCallbacks(header http.Header, body []byte) ([]Callback, error) {
	_ = header
	var envelope struct {
		NotificationItems []struct {
			NotificationRequestItem adyenNotificationItem `json:"NotificationRequestItem"`
		} `json:"notificationItems"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("adyen: decode callback: %w", err)
	}
	if len(envelope.NotificationItems) == 0 {
		return nil, fmt.Errorf("adyen: empty notification")
	}
	out := make([]Callback, 0, len(envelope.NotificationItems))
	for _, entry := range envelope.NotificationItems {
		cb, err := p.verifyNotificationItem(entry.NotificationRequestItem)
		if err != nil {
			return nil, err
		}
		out = append(out, cb)
	}
	return out, nil
}

func (p *Adyen) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	cbs, err := p.VerifyCallbacks(header, body)
	if err != nil {
		return Callback{}, err
	}
	if len(cbs) == 0 {
		return Callback{}, fmt.Errorf("adyen: empty notification")
	}
	return cbs[0], nil
}

// CallbackAckBody is the exact acknowledgement Adyen expects for a handled
// webhook batch; anything else makes Adyen retry the notification.
func (p *Adyen) CallbackAckBody() string { return "[accepted]" }

// adyenBool renders a JSON boolean or the string "true"/"false" as "true"/"false".
func adyenBool(raw json.RawMessage) string {
	s := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	return strings.ToLower(s)
}
