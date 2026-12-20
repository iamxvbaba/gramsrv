package paymentproviders

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// SeverPay is a RUB acquirer. Requests and callbacks are signed with HMAC-SHA256
// over a canonical (sorted-key, compact) JSON body; the signature rides in the
// body's sign field.
type SeverPay struct {
	mid, token, baseURL, currency string
	client                        *http.Client
}

func (p *SeverPay) ID() string          { return "severpay" }
func (p *SeverPay) DisplayName() string { return "SeverPay" }
func (p *SeverPay) Kind() Kind          { return KindFiat }
func (p *SeverPay) Currency() string    { return p.currency }

func severSign(token string, body map[string]any) string {
	serialized, err := marshalCompact(body)
	if err != nil {
		return ""
	}
	return hmacSHA256Hex([]byte(token), []byte(serialized))
}

func severSignPayload(token string, body map[string]any) (string, error) {
	copyBody := make(map[string]any, len(body))
	for key, value := range body {
		if key != "sign" {
			copyBody[key] = value
		}
	}
	serialized, err := marshalCompact(copyBody)
	if err != nil {
		return "", err
	}
	return hmacSHA256Hex([]byte(token), []byte(serialized)), nil
}

func (p *SeverPay) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	body := map[string]any{
		"order_id":     req.OrderID,
		"amount":       jsonNumberString(req.Amount),
		"currency":     p.currency,
		"client_email": fmt.Sprintf("%d@telegram.org", req.BuyerUserID),
		"client_id":    fmt.Sprintf("%d", req.BuyerUserID),
		"mid":          p.mid,
		"salt":         randomHex(16),
	}
	if req.ReturnURL != "" {
		body["url_return"] = req.ReturnURL
	}
	body["sign"] = severSign(p.token, body)
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/payin/create", nil, body)
	if err != nil {
		return Charge{}, fmt.Errorf("severpay: create: %w", err)
	}
	if status != http.StatusOK {
		return Charge{}, fmt.Errorf("severpay: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		Status bool `json:"status"`
		Data   struct {
			ID       string `json:"id"`
			URL      string `json:"url"`
			ExpireAt int64  `json:"expire_at"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("severpay: decode: %w", err)
	}
	if !parsed.Status || parsed.Data.ID == "" || parsed.Data.URL == "" {
		return Charge{}, fmt.Errorf("severpay: rejected: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: parsed.Data.ID, PayURL: parsed.Data.URL, ExpiresAt: int(parsed.Data.ExpireAt)}, nil
}

func (p *SeverPay) VerifyCallback(_ http.Header, body []byte) (Callback, error) {
	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Callback{}, fmt.Errorf("severpay: decode callback: %w", err)
	}
	received, _ := parsed["sign"].(string)
	expected, err := severSignPayload(p.token, parsed)
	if err != nil || received == "" || !constantTimeEqualFold(expected, received) {
		return Callback{}, fmt.Errorf("severpay: invalid signature")
	}
	data, _ := parsed["data"].(map[string]any)
	if data == nil {
		return Callback{}, fmt.Errorf("severpay: missing data")
	}
	status := anyString(data["status"])
	return Callback{
		ProviderPaymentID: anyString(data["id"]), Status: status, Paid: status == "success",
		Amount: anyString(data["amount"]), Currency: strings.ToUpper(anyString(data["currency"])),
	}, nil
}

func randomHex(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
