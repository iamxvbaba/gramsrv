package paymentproviders

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// YooKassa is a RUB card/SBP acquirer. Payments are created with Basic auth and
// an Idempotence-Key; the callback carries no signature, so Check re-reads the
// authoritative status (fail-closed).
type YooKassa struct {
	shopID, secretKey, baseURL, returnURL string
	client                                *http.Client
}

func (p *YooKassa) ID() string          { return "yookassa" }
func (p *YooKassa) DisplayName() string { return "YooKassa" }
func (p *YooKassa) Kind() Kind          { return KindFiat }
func (p *YooKassa) Currency() string    { return "RUB" }

func (p *YooKassa) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	returnURL := firstNonEmpty(req.ReturnURL, p.returnURL)
	body := map[string]any{
		"amount":       map[string]any{"value": req.Amount, "currency": "RUB"},
		"capture":      true,
		"confirmation": map[string]any{"type": "redirect", "return_url": returnURL},
		"description":  req.Description,
		"metadata":     map[string]any{"token": req.Token},
	}
	header := headerBasic(p.shopID, p.secretKey)
	header.Set("Idempotence-Key", req.Token)
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/payments", header, body)
	if err != nil {
		return Charge{}, fmt.Errorf("yookassa: create: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return Charge{}, fmt.Errorf("yookassa: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		ID           string `json:"id"`
		Confirmation struct {
			URL string `json:"confirmation_url"`
		} `json:"confirmation"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("yookassa: decode: %w", err)
	}
	if parsed.ID == "" || parsed.Confirmation.URL == "" {
		return Charge{}, fmt.Errorf("yookassa: incomplete response: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: parsed.ID, PayURL: parsed.Confirmation.URL}, nil
}

func (p *YooKassa) VerifyCallback(_ http.Header, body []byte) (Callback, error) {
	var parsed struct {
		Event  string `json:"event"`
		Object struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Paid   bool   `json:"paid"`
			Amount struct {
				Value    string `json:"value"`
				Currency string `json:"currency"`
			} `json:"amount"`
		} `json:"object"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Callback{}, fmt.Errorf("yookassa: decode callback: %w", err)
	}
	paid := parsed.Event == "payment.succeeded" && parsed.Object.Status == "succeeded" && parsed.Object.Paid
	return Callback{
		ProviderPaymentID: parsed.Object.ID, Status: parsed.Object.Status, Paid: paid,
		Amount: parsed.Object.Amount.Value, Currency: strings.ToUpper(parsed.Object.Amount.Currency),
	}, nil
}

// Check re-reads the payment from the API; the callback is unsigned.
func (p *YooKassa) Check(ctx context.Context, providerPaymentID string) (Callback, error) {
	status, raw, err := doRequest(ctx, p.client, http.MethodGet, p.baseURL+"/payments/"+url.PathEscape(providerPaymentID), headerBasic(p.shopID, p.secretKey), nil)
	if err != nil {
		return Callback{}, fmt.Errorf("yookassa: check: %w", err)
	}
	if status != http.StatusOK {
		return Callback{}, fmt.Errorf("yookassa: check %s", statusSnippet(status, raw))
	}
	var parsed struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Paid   bool   `json:"paid"`
		Amount struct {
			Value    string `json:"value"`
			Currency string `json:"currency"`
		} `json:"amount"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Callback{}, fmt.Errorf("yookassa: decode check: %w", err)
	}
	return Callback{
		ProviderPaymentID: parsed.ID, Status: parsed.Status, Paid: parsed.Status == "succeeded" && parsed.Paid,
		Amount: parsed.Amount.Value, Currency: strings.ToUpper(parsed.Amount.Currency),
	}, nil
}
