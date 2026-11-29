package paymentproviders

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// Cashera is a RUB acquirer. Amounts are integer kopecks; the callback is
// authenticated with the same static X-Api-Key / X-Secret headers as the API.
type Cashera struct {
	apiKey, apiSecret, baseURL string
	client                     *http.Client
}

func (p *Cashera) ID() string          { return "cashera" }
func (p *Cashera) DisplayName() string { return "Cashera" }
func (p *Cashera) Kind() Kind          { return KindFiat }
func (p *Cashera) Currency() string    { return "RUB" }

func (p *Cashera) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	header := http.Header{"Content-Type": []string{"application/json"}, "X-Api-Key": []string{p.apiKey}}
	body := map[string]any{
		"amount":      decimalMinor(req.Amount),
		"currency":    "RUB",
		"external_id": req.OrderID,
		"description": req.Description,
	}
	if req.CallbackURL != "" {
		body["callback_url"] = req.CallbackURL
	}
	if req.ReturnURL != "" {
		body["success_url"] = req.ReturnURL
		body["fail_url"] = req.ReturnURL
	}
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/integration/transactions", header, body)
	if err != nil {
		return Charge{}, fmt.Errorf("cashera: create: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return Charge{}, fmt.Errorf("cashera: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		UUID       string `json:"uuid"`
		PaymentURL string `json:"payment_url"`
		ExpiresAt  int64  `json:"expires_at"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("cashera: decode: %w", err)
	}
	if parsed.UUID == "" || parsed.PaymentURL == "" {
		return Charge{}, fmt.Errorf("cashera: incomplete response: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: parsed.UUID, PayURL: parsed.PaymentURL, ExpiresAt: int(parsed.ExpiresAt)}, nil
}

func (p *Cashera) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	if p.apiKey == "" || p.apiSecret == "" ||
		subtle.ConstantTimeCompare([]byte(header.Get("X-Api-Key")), []byte(p.apiKey)) != 1 ||
		subtle.ConstantTimeCompare([]byte(header.Get("X-Secret")), []byte(p.apiSecret)) != 1 {
		return Callback{}, fmt.Errorf("cashera: invalid webhook credentials")
	}
	var parsed struct {
		Event       string `json:"event"`
		Transaction struct {
			UUID     string `json:"uuid"`
			Status   string `json:"status"`
			Amount   int64  `json:"amount"`
			Currency string `json:"currency"`
		} `json:"transaction"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Callback{}, fmt.Errorf("cashera: decode callback: %w", err)
	}
	status := strings.ToLower(strings.TrimSpace(parsed.Transaction.Status))
	currency := strings.ToUpper(parsed.Transaction.Currency)
	return Callback{
		ProviderPaymentID: parsed.Transaction.UUID, Status: status, Paid: status == "paid",
		Amount: formatMinor(currency, parsed.Transaction.Amount), Currency: currency,
	}, nil
}
