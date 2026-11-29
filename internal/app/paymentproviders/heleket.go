package paymentproviders

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Heleket invoices in RUB and converts to a crypto asset. Its request signature
// is MD5 over base64(compact-JSON) + api key; the callback carries the same
// signature in the body's sign field, computed over the body with the sign
// field removed and keys in their original order.
type Heleket struct {
	merchantID      string
	apiKey          string
	baseURL         string
	defaultCurrency string
	network         string
	lifetime        int
	client          *http.Client
}

// HeleketConfig configures a Heleket provider.
type HeleketConfig struct {
	MerchantID      string
	APIKey          string
	BaseURL         string
	DefaultCurrency string
	Network         string
	LifetimeSeconds int
	HTTPClient      *http.Client
}

// NewHeleket builds a Heleket provider.
func NewHeleket(cfg HeleketConfig) *Heleket {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = "https://api.heleket.com/v1"
	}
	lifetime := cfg.LifetimeSeconds
	if lifetime < 300 {
		lifetime = 300
	}
	if lifetime > 43200 {
		lifetime = 43200
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &Heleket{
		merchantID: cfg.MerchantID, apiKey: cfg.APIKey, baseURL: base,
		defaultCurrency: strings.TrimSpace(cfg.DefaultCurrency), network: strings.TrimSpace(cfg.Network),
		lifetime: lifetime, client: client,
	}
}

func (h *Heleket) ID() string          { return "heleket" }
func (h *Heleket) DisplayName() string { return "Heleket" }
func (h *Heleket) Kind() Kind          { return KindCrypto }
func (h *Heleket) Currency() string    { return "RUB" }

func heleketSign(body, apiKey string) string {
	encoded := base64.StdEncoding.EncodeToString([]byte(body))
	sum := md5.Sum([]byte(encoded + apiKey))
	return hex.EncodeToString(sum[:])
}

func heleketEscapeSlash(body string) string {
	return strings.ReplaceAll(body, "/", `\/`)
}

func (h *Heleket) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	body := map[string]any{
		"amount":   req.Amount,
		"currency": req.Currency,
		"order_id": req.OrderID,
		"lifetime": h.lifetime,
	}
	if h.defaultCurrency != "" {
		body["to_currency"] = h.defaultCurrency
	}
	if h.network != "" {
		body["network"] = h.network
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
	signed := heleketEscapeSlash(serialized)
	sign := heleketSign(signed, h.apiKey)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, h.baseURL+"/payment", bytes.NewReader([]byte(signed)))
	if err != nil {
		return Charge{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("merchant", h.merchantID)
	httpReq.Header.Set("sign", sign)
	resp, err := h.client.Do(httpReq)
	if err != nil {
		return Charge{}, fmt.Errorf("heleket: create payment: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Charge{}, fmt.Errorf("heleket: read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return Charge{}, fmt.Errorf("heleket: create status %d: %s", resp.StatusCode, snippet(respBody))
	}
	var parsed struct {
		State  int `json:"state"`
		Result struct {
			UUID      string `json:"uuid"`
			OrderID   string `json:"order_id"`
			URL       string `json:"url"`
			Status    string `json:"status"`
			ExpiredAt int64  `json:"expired_at"`
		} `json:"result"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return Charge{}, fmt.Errorf("heleket: decode response: %w", err)
	}
	if parsed.State != 0 || parsed.Result.UUID == "" {
		return Charge{}, fmt.Errorf("heleket: create rejected: %s", snippet(respBody))
	}
	return Charge{
		ProviderPaymentID: parsed.Result.UUID,
		PayURL:            parsed.Result.URL,
		ExpiresAt:         int(parsed.Result.ExpiredAt),
	}, nil
}

func (h *Heleket) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	_ = header
	pairs, err := orderedPairs(body)
	if err != nil {
		return Callback{}, fmt.Errorf("heleket: decode callback: %w", err)
	}
	var (
		signature string
		fields    = make(map[string]string, len(pairs))
		kept      = make([]orderedPair, 0, len(pairs))
	)
	for _, p := range pairs {
		if p.key == "sign" {
			_ = json.Unmarshal(p.value, &signature)
			continue
		}
		kept = append(kept, p)
		var s string
		if err := json.Unmarshal(p.value, &s); err == nil {
			fields[p.key] = s
		}
	}
	if signature == "" {
		return Callback{}, fmt.Errorf("heleket: missing signature")
	}
	expected := heleketSign(heleketEscapeSlash(marshalOrderedPairs(kept)), h.apiKey)
	if !hmac.Equal([]byte(expected), []byte(signature)) {
		return Callback{}, fmt.Errorf("heleket: invalid signature")
	}
	status := firstNonEmpty(fields["status"], fields["payment_status"])
	paid := status == "paid" || status == "paid_over"
	return Callback{
		ProviderPaymentID: firstNonEmpty(fields["uuid"], fields["order_id"]),
		Status:            status,
		Paid:              paid,
		Amount:            firstNonEmpty(fields["payment_amount"], fields["amount"]),
		Currency:          strings.ToUpper(fields["currency"]),
	}, nil
}
