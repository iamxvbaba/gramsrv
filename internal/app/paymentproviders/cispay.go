package paymentproviders

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// CisPay is a RUB acquirer. Amounts are integer kopecks; the callback is signed
// HMAC-SHA256 over the raw body.
type CisPay struct {
	shopID, apiKey, baseURL string
	client                  *http.Client
}

func (p *CisPay) ID() string          { return "cispay" }
func (p *CisPay) DisplayName() string { return "CisPay" }
func (p *CisPay) Kind() Kind          { return KindFiat }
func (p *CisPay) Currency() string    { return "RUB" }

func (p *CisPay) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	header := http.Header{
		"Content-Type": []string{"application/json"},
		"X-Shop-Id":    []string{p.shopID},
		"X-Api-Key":    []string{p.apiKey},
	}
	body := map[string]any{
		"amount":   decimalMinor(req.Amount),
		"currency": "RUB",
		"order_id": req.OrderID,
	}
	if req.Description != "" {
		body["description"] = req.Description
	}
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/payments", header, body)
	if err != nil {
		return Charge{}, fmt.Errorf("cispay: create: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return Charge{}, fmt.Errorf("cispay: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		ID           string `json:"id"`
		PaymentURL   string `json:"payment_url"`
		ExpiresInSec int    `json:"expires_in_seconds"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("cispay: decode: %w", err)
	}
	if parsed.ID == "" || parsed.PaymentURL == "" {
		return Charge{}, fmt.Errorf("cispay: incomplete response: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: parsed.ID, PayURL: parsed.PaymentURL}, nil
}

func (p *CisPay) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	signature := header.Get("X-Signature")
	if signature == "" || !constantTimeEqualFold(hmacSHA256Hex([]byte(p.apiKey), body), signature) {
		return Callback{}, fmt.Errorf("cispay: invalid signature")
	}
	var parsed struct {
		ID       string      `json:"id"`
		OrderID  string      `json:"order_id"`
		Status   string      `json:"status"`
		Amount   json.Number `json:"amount"`
		Currency string      `json:"currency"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Callback{}, fmt.Errorf("cispay: decode callback: %w", err)
	}
	status := strings.ToUpper(strings.TrimSpace(parsed.Status))
	currency := strings.ToUpper(parsed.Currency)
	return Callback{
		ProviderPaymentID: parsed.ID, Status: status, Paid: status == "PAID",
		Amount: formatMinor(currency, asInt64(parsed.Amount)), Currency: currency,
	}, nil
}

var _ = strconv.Itoa
