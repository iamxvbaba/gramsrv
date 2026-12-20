package paymentproviders

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// Donut is a RUB P2P acquirer whose callbacks carry an HMAC-SHA256 signature in
// the body.
type Donut struct {
	token, secret, baseURL, currency, methodID string
	client                                     *http.Client
}

func (p *Donut) ID() string          { return "donut" }
func (p *Donut) DisplayName() string { return "Donut" }
func (p *Donut) Kind() Kind          { return KindFiat }
func (p *Donut) Currency() string    { return p.currency }

func (p *Donut) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	customerID := fmt.Sprintf("%d", req.BuyerUserID)
	body := map[string]any{
		"token":       p.token,
		"order_id":    req.OrderID,
		"amount":      map[string]any{"value": req.Amount, "currency": p.currency},
		"customer":    map[string]any{"id": customerID},
		"redirect":    "true",
		"description": req.Description,
	}
	if p.methodID != "" {
		body["method_id"] = p.methodID
	}
	if req.CallbackURL != "" {
		body["callback_url"] = req.CallbackURL
	}
	if req.ReturnURL != "" {
		body["return_url"] = req.ReturnURL
	}
	body["signature"] = kvSignature(p.secret, []kvPart{
		{"token", p.token},
		{"order_id", req.OrderID},
		{"amount.value", req.Amount},
		{"amount.currency", p.currency},
		{"customer.id", customerID},
		{"redirect", "true"},
	})
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/p2p_payin", nil, body)
	if err != nil {
		return Charge{}, fmt.Errorf("donut: create: %w", err)
	}
	if status != http.StatusOK {
		return Charge{}, fmt.Errorf("donut: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		TransactionID string `json:"transaction_id"`
		Details       struct {
			QRCodeURL   string `json:"qrcode_url"`
			RedirectURL string `json:"redirect_url"`
		} `json:"details"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("donut: decode: %w", err)
	}
	payURL := firstNonEmpty(parsed.Details.QRCodeURL, parsed.Details.RedirectURL)
	if parsed.TransactionID == "" || payURL == "" {
		return Charge{}, fmt.Errorf("donut: incomplete response: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: parsed.TransactionID, PayURL: payURL}, nil
}

func (p *Donut) VerifyCallback(_ http.Header, body []byte) (Callback, error) {
	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Callback{}, fmt.Errorf("donut: decode callback: %w", err)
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
		return Callback{}, fmt.Errorf("donut: invalid signature")
	}
	statusType := strings.ToLower(anyString(status["type"]))
	return Callback{
		ProviderPaymentID: anyString(parsed["transaction_id"]), Status: statusType, Paid: statusType == "success",
		Amount: anyString(amount["value"]), Currency: strings.ToUpper(anyString(amount["currency"])),
	}, nil
}
