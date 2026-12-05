package paymentproviders

import (
	"bytes"
	"context"
	"crypto/hmac"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Cryptomus is a crypto checkout. Requests and webhooks are signed with
// MD5(base64(compact JSON) + api key); like PHP's json_encode the signed JSON
// escapes forward slashes, so the webhook body is re-escaped before verifying.
type Cryptomus struct {
	merchantID string
	apiKey     string
	baseURL    string
	currency   string
	client     *http.Client
}

// CryptomusConfig configures a Cryptomus provider.
type CryptomusConfig struct {
	MerchantID string
	APIKey     string
	BaseURL    string
	Currency   string
	HTTPClient *http.Client
}

// NewCryptomus builds a Cryptomus provider. A blank currency defaults to USD.
func NewCryptomus(cfg CryptomusConfig) *Cryptomus {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = "https://api.cryptomus.com"
	}
	currency := strings.ToUpper(strings.TrimSpace(cfg.Currency))
	if currency == "" {
		currency = "USD"
	}
	client := cfg.HTTPClient
	if client == nil {
		client = newHTTPClient()
	}
	return &Cryptomus{merchantID: cfg.MerchantID, apiKey: cfg.APIKey, baseURL: base, currency: currency, client: client}
}

func (p *Cryptomus) ID() string          { return "cryptomus" }
func (p *Cryptomus) DisplayName() string { return "Cryptomus" }
func (p *Cryptomus) Kind() Kind          { return KindCrypto }
func (p *Cryptomus) Currency() string    { return p.currency }

func cryptomusEscapeSlash(body string) string {
	return strings.ReplaceAll(body, "/", `\/`)
}

// cryptomusSign is MD5(base64(body) + apiKey) with body already escaped.
func cryptomusSign(body, apiKey string) string {
	return md5Hex(base64.StdEncoding.EncodeToString([]byte(body)) + apiKey)
}

func (p *Cryptomus) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	body := map[string]any{
		"amount":   req.Amount,
		"currency": p.currency,
		"order_id": firstNonEmpty(req.OrderID, req.Token),
	}
	if req.CallbackURL != "" {
		body["url_callback"] = req.CallbackURL
	}
	if req.ReturnURL != "" {
		body["url_return"] = req.ReturnURL
	}
	serialized, err := marshalCompact(body)
	if err != nil {
		return Charge{}, err
	}
	signed := cryptomusEscapeSlash(serialized)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/v1/payment", bytes.NewReader([]byte(signed)))
	if err != nil {
		return Charge{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("merchant", p.merchantID)
	httpReq.Header.Set("sign", cryptomusSign(signed, p.apiKey))
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return Charge{}, fmt.Errorf("cryptomus: create payment: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Charge{}, fmt.Errorf("cryptomus: read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return Charge{}, fmt.Errorf("cryptomus: create status %d: %s", resp.StatusCode, snippet(respBody))
	}
	var parsed struct {
		State  int `json:"state"`
		Result struct {
			UUID string `json:"uuid"`
			URL  string `json:"url"`
		} `json:"result"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return Charge{}, fmt.Errorf("cryptomus: decode response: %w", err)
	}
	if parsed.Result.UUID == "" || parsed.Result.URL == "" {
		return Charge{}, fmt.Errorf("cryptomus: create rejected: %s", snippet(respBody))
	}
	return Charge{ProviderPaymentID: parsed.Result.UUID, PayURL: parsed.Result.URL}, nil
}

func (p *Cryptomus) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	_ = header
	pairs, err := orderedPairs(body)
	if err != nil {
		return Callback{}, fmt.Errorf("cryptomus: decode callback: %w", err)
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
		return Callback{}, fmt.Errorf("cryptomus: missing signature")
	}
	expected := cryptomusSign(cryptomusEscapeSlash(marshalOrderedPairs(kept)), p.apiKey)
	if !hmac.Equal([]byte(expected), []byte(signature)) {
		return Callback{}, fmt.Errorf("cryptomus: invalid signature")
	}
	var parsed struct {
		UUID     string `json:"uuid"`
		Status   string `json:"status"`
		Amount   string `json:"amount"`
		Currency string `json:"currency"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Callback{}, fmt.Errorf("cryptomus: decode callback: %w", err)
	}
	status := strings.ToLower(strings.TrimSpace(parsed.Status))
	return Callback{
		ProviderPaymentID: parsed.UUID,
		Status:            status,
		Paid:              status == "paid" || status == "paid_over",
		Amount:            parsed.Amount,
		Currency:          strings.ToUpper(parsed.Currency),
	}, nil
}
