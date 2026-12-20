package paymentproviders

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// Jupiter (FPGate P2P) is a RUB acquirer whose callbacks carry an HMAC-SHA256
// signature in the body itself.
type Jupiter struct {
	token, secret, baseURL, currency           string
	methodID                                   string
	fallbackEmail, fallbackPhone, fallbackName string
	client                                     *http.Client
}

func (p *Jupiter) ID() string          { return "jupiter" }
func (p *Jupiter) DisplayName() string { return "Jupiter" }
func (p *Jupiter) Kind() Kind          { return KindFiat }
func (p *Jupiter) Currency() string    { return p.currency }

func (p *Jupiter) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	body := map[string]any{
		"token":    p.token,
		"order_id": req.OrderID,
		"amount":   map[string]any{"value": req.Amount, "currency": p.currency},
		"customer": map[string]any{
			"id":    fmt.Sprintf("%d", req.BuyerUserID),
			"email": firstNonEmpty(req.BuyerEmail, p.fallbackEmail),
			"phone": p.fallbackPhone,
			"name":  p.fallbackName,
		},
		"redirect":    "false",
		"description": req.Description,
	}
	if p.methodID != "" {
		body["method_id"] = p.methodID
	}
	if req.CallbackURL != "" {
		body["callback_url"] = req.CallbackURL
	}
	body["signature"] = kvSignature(p.secret, []kvPart{
		{"token", p.token},
		{"order_id", req.OrderID},
		{"amount.value", req.Amount},
		{"amount.currency", p.currency},
		{"customer.id", fmt.Sprintf("%d", req.BuyerUserID)},
		{"redirect", "false"},
	})
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/p2p_payin_v2.1", nil, body)
	if err != nil {
		return Charge{}, fmt.Errorf("jupiter: create: %w", err)
	}
	if status != http.StatusOK {
		return Charge{}, fmt.Errorf("jupiter: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		TransactionID string `json:"transaction_id"`
		Details       struct {
			QRCodeURL string `json:"qrcode_url"`
			URL       string `json:"url"`
		} `json:"details"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("jupiter: decode: %w", err)
	}
	payURL := firstNonEmpty(parsed.Details.QRCodeURL, parsed.Details.URL)
	if parsed.TransactionID == "" || payURL == "" {
		return Charge{}, fmt.Errorf("jupiter: incomplete response: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: parsed.TransactionID, PayURL: payURL}, nil
}

func (p *Jupiter) VerifyCallback(_ http.Header, body []byte) (Callback, error) {
	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Callback{}, fmt.Errorf("jupiter: decode callback: %w", err)
	}
	amount, _ := parsed["amount"].(map[string]any)
	status, _ := parsed["status"].(map[string]any)
	received := anyString(parsed["signature"])
	expected := kvSignature(p.secret, []kvPart{
		{"token", anyString(parsed["token"])},
		{"transaction_id", anyString(parsed["transaction_id"])},
		{"order_id", anyString(parsed["order_id"])},
		{"amount.value", anyString(amount["value"])},
		{"amount.currency", anyString(amount["currency"])},
		{"recalculated", anyString(parsed["recalculated"])},
		{"status.type", anyString(status["type"])},
	})
	if received == "" || !constantTimeEqualFold(expected, received) {
		return Callback{}, fmt.Errorf("jupiter: invalid signature")
	}
	statusType := strings.ToLower(anyString(status["type"]))
	return Callback{
		ProviderPaymentID: anyString(parsed["transaction_id"]), Status: statusType, Paid: statusType == "success",
		Amount: anyString(amount["value"]), Currency: strings.ToUpper(anyString(amount["currency"])),
	}, nil
}
