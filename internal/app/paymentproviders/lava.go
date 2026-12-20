package paymentproviders

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// Lava (Lava Business) is a RUB acquirer. The create request signs the exact raw
// body bytes; the callback signs either the raw body or its canonical form.
type Lava struct {
	shopID, secretKey, webhookSecret, baseURL, currency string
	client                                              *http.Client
}

func (p *Lava) ID() string          { return "lava" }
func (p *Lava) DisplayName() string { return "Lava" }
func (p *Lava) Kind() Kind          { return KindFiat }
func (p *Lava) Currency() string    { return p.currency }

func (p *Lava) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	body := map[string]any{
		"sum":     jsonNumberString(req.Amount),
		"orderId": req.OrderID,
		"shopId":  p.shopID,
	}
	if req.CallbackURL != "" {
		body["hookUrl"] = req.CallbackURL
	}
	if req.ReturnURL != "" {
		body["successUrl"] = req.ReturnURL
		body["failUrl"] = req.ReturnURL
	}
	if req.Description != "" {
		body["comment"] = req.Description
	}
	serialized, err := marshalCompact(body)
	if err != nil {
		return Charge{}, err
	}
	header := http.Header{
		"Content-Type": []string{"application/json"},
		"Signature":    []string{hmacSHA256Hex([]byte(p.secretKey), []byte(serialized))},
	}
	status, raw, err := doRequest(ctx, p.client, http.MethodPost, p.baseURL+"/business/invoice/create", header, []byte(serialized))
	if err != nil {
		return Charge{}, fmt.Errorf("lava: create: %w", err)
	}
	if status != http.StatusOK {
		return Charge{}, fmt.Errorf("lava: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		Data struct {
			ID        string `json:"id"`
			InvoiceID string `json:"invoice_id"`
			URL       string `json:"url"`
			PaymentU  string `json:"payment_url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("lava: decode: %w", err)
	}
	id := firstNonEmpty(parsed.Data.ID, parsed.Data.InvoiceID)
	payURL := firstNonEmpty(parsed.Data.URL, parsed.Data.PaymentU)
	if id == "" || payURL == "" {
		return Charge{}, fmt.Errorf("lava: incomplete response: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: id, PayURL: payURL}, nil
}

func (p *Lava) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	signature := firstNonEmpty(header.Get("Authorization"), header.Get("Signature"))
	if signature == "" {
		return Callback{}, fmt.Errorf("lava: missing signature")
	}
	valid := constantTimeEqualFold(hmacSHA256Hex([]byte(p.webhookSecret), body), signature)
	if !valid {
		var parsed map[string]any
		if json.Unmarshal(body, &parsed) == nil {
			delete(parsed, "signature")
			if serialized, err := marshalCompact(parsed); err == nil {
				valid = constantTimeEqualFold(hmacSHA256Hex([]byte(p.webhookSecret), []byte(serialized)), signature)
			}
		}
	}
	if !valid {
		return Callback{}, fmt.Errorf("lava: invalid signature")
	}
	var parsed struct {
		InvoiceID string `json:"invoice_id"`
		OrderID   string `json:"order_id"`
		Status    string `json:"status"`
		Amount    string `json:"amount"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Callback{}, fmt.Errorf("lava: decode callback: %w", err)
	}
	status := strings.ToLower(strings.TrimSpace(parsed.Status))
	return Callback{
		ProviderPaymentID: firstNonEmpty(parsed.InvoiceID, parsed.OrderID), Status: status, Paid: status == "success",
		Amount: parsed.Amount, Currency: "RUB",
	}, nil
}
