package paymentproviders

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// RioPay is a RUB acquirer. Orders are created with an X-Api-Token header; the
// callback is signed HMAC-SHA512 over the raw body.
type RioPay struct {
	apiToken, webhookSecret, baseURL string
	client                           *http.Client
}

func (p *RioPay) ID() string          { return "riopay" }
func (p *RioPay) DisplayName() string { return "RioPay" }
func (p *RioPay) Kind() Kind          { return KindFiat }
func (p *RioPay) Currency() string    { return "RUB" }

func (p *RioPay) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	header := http.Header{"Content-Type": []string{"application/json"}, "X-Api-Token": []string{p.apiToken}}
	body := map[string]any{
		"amount":     req.Amount,
		"externalId": req.OrderID,
		"purpose":    req.Description,
	}
	if req.ReturnURL != "" {
		body["successUrl"] = req.ReturnURL
	}
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/v1/orders", header, body)
	if err != nil {
		return Charge{}, fmt.Errorf("riopay: create: %w", err)
	}
	if status != http.StatusCreated && status != http.StatusOK {
		return Charge{}, fmt.Errorf("riopay: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		ID          string `json:"id"`
		PaymentLink string `json:"paymentLink"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("riopay: decode: %w", err)
	}
	if parsed.ID == "" || parsed.PaymentLink == "" {
		return Charge{}, fmt.Errorf("riopay: incomplete response: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: parsed.ID, PayURL: parsed.PaymentLink}, nil
}

func (p *RioPay) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	signature := firstNonEmpty(header.Get("X-Signature"), header.Get("x-signature"))
	if signature == "" {
		return Callback{}, fmt.Errorf("riopay: missing signature")
	}
	secret := firstNonEmpty(p.webhookSecret, p.apiToken)
	if !constantTimeEqualFold(hmacSHA512Hex([]byte(secret), body), signature) {
		return Callback{}, fmt.Errorf("riopay: invalid signature")
	}
	var parsed struct {
		ID         string `json:"id"`
		ExternalID string `json:"externalId"`
		Status     string `json:"status"`
		Amount     string `json:"amount"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Callback{}, fmt.Errorf("riopay: decode callback: %w", err)
	}
	status := strings.ToUpper(strings.TrimSpace(parsed.Status))
	return Callback{ProviderPaymentID: parsed.ID, Status: status, Paid: status == "COMPLETED", Amount: parsed.Amount, Currency: "RUB"}, nil
}
