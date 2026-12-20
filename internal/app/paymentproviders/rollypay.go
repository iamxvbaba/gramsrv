package paymentproviders

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// RollyPay is a RUB acquirer. Payments are created with an API key and a nonce;
// the callback is signed HMAC-SHA256 over "<timestamp>.<raw body>".
type RollyPay struct {
	apiKey, secretKey, baseURL string
	client                     *http.Client
}

func (p *RollyPay) ID() string          { return "rollypay" }
func (p *RollyPay) DisplayName() string { return "RollyPay" }
func (p *RollyPay) Kind() Kind          { return KindFiat }
func (p *RollyPay) Currency() string    { return "RUB" }

func (p *RollyPay) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	header := http.Header{
		"Content-Type": []string{"application/json"},
		"X-Api-Key":    []string{p.apiKey},
		"X-Nonce":      []string{randomHex(16)},
	}
	body := map[string]any{
		"amount":           req.Amount,
		"payment_currency": "RUB",
		"order_id":         req.OrderID,
		"description":      req.Description,
	}
	if req.ReturnURL != "" {
		body["redirect_url"] = req.ReturnURL
	}
	if req.BuyerUserID != 0 {
		body["customer_id"] = fmt.Sprintf("%d", req.BuyerUserID)
	}
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/payments", header, body)
	if err != nil {
		return Charge{}, fmt.Errorf("rollypay: create: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return Charge{}, fmt.Errorf("rollypay: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		PaymentID string `json:"payment_id"`
		PayURL    string `json:"pay_url"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("rollypay: decode: %w", err)
	}
	if parsed.PaymentID == "" || parsed.PayURL == "" {
		return Charge{}, fmt.Errorf("rollypay: incomplete response: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: parsed.PaymentID, PayURL: parsed.PayURL}, nil
}

func (p *RollyPay) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	signature := header.Get("X-Signature")
	timestamp := header.Get("X-Timestamp")
	if signature == "" || timestamp == "" {
		return Callback{}, fmt.Errorf("rollypay: missing signature")
	}
	message := timestamp + "." + string(body)
	if !constantTimeEqualFold(hmacSHA256Hex([]byte(p.secretKey), []byte(message)), signature) {
		return Callback{}, fmt.Errorf("rollypay: invalid signature")
	}
	var parsed struct {
		PaymentID string `json:"payment_id"`
		OrderID   string `json:"order_id"`
		Status    string `json:"status"`
		EventType string `json:"event_type"`
		Amount    string `json:"amount"`
		Currency  string `json:"currency"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Callback{}, fmt.Errorf("rollypay: decode callback: %w", err)
	}
	status := strings.ToLower(strings.TrimSpace(parsed.Status))
	paid := parsed.EventType == "payment.paid" || status == "paid"
	return Callback{
		ProviderPaymentID: firstNonEmpty(parsed.PaymentID, parsed.OrderID), Status: status, Paid: paid,
		Amount: parsed.Amount, Currency: strings.ToUpper(parsed.Currency),
	}, nil
}
