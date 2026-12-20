package paymentproviders

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Overpay is a RUB/EUR acquirer using HTTP Basic auth (and, in production, mTLS
// at the operator's proxy). Its callback is unsigned, so Check re-reads the
// authoritative order status.
type Overpay struct {
	username, password, baseURL, currency, projectID string
	client                                           *http.Client
}

func (p *Overpay) ID() string          { return "overpay" }
func (p *Overpay) DisplayName() string { return "Overpay" }
func (p *Overpay) Kind() Kind          { return KindFiat }
func (p *Overpay) Currency() string    { return p.currency }

func (p *Overpay) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	form := url.Values{}
	form.Set("amount", req.Amount)
	form.Set("currency", p.currency)
	form.Set("projectId", p.projectID)
	form.Set("merchantTransactionId", req.OrderID)
	if req.Description != "" {
		form.Set("description", req.Description)
	}
	if req.ReturnURL != "" {
		form.Set("returnUrl", req.ReturnURL)
	}
	header := http.Header{}
	header.Set("Authorization", headerBasic(p.username, p.password).Get("Authorization"))
	header.Set("Content-Type", "application/x-www-form-urlencoded")
	status, raw, err := doRequest(ctx, p.client, http.MethodPost, p.baseURL+"/orders/", header, []byte(form.Encode()))
	if err != nil {
		return Charge{}, fmt.Errorf("overpay: create: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return Charge{}, fmt.Errorf("overpay: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		ResultURL string `json:"resultUrl"`
		ID        string `json:"id"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("overpay: decode: %w", err)
	}
	if parsed.ID == "" || parsed.ResultURL == "" {
		return Charge{}, fmt.Errorf("overpay: incomplete response: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: parsed.ID, PayURL: parsed.ResultURL}, nil
}

func (p *Overpay) VerifyCallback(_ http.Header, body []byte) (Callback, error) {
	var parsed struct {
		ID                    string `json:"id"`
		MerchantTransactionID string `json:"merchantTransactionId"`
		Status                string `json:"status"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Callback{}, fmt.Errorf("overpay: decode callback: %w", err)
	}
	status := strings.ToLower(strings.TrimSpace(parsed.Status))
	return Callback{ProviderPaymentID: parsed.ID, Status: status, Paid: status == "charged"}, nil
}

type overpayOrder struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Amount   any    `json:"amount"`
	Currency string `json:"currency"`
}

// Check re-reads the order; the Overpay callback is not signed. The order id,
// amount and currency all come from the authenticated API response so a forged
// or misattributed callback cannot settle an intent.
func (p *Overpay) Check(ctx context.Context, providerPaymentID string) (Callback, error) {
	header := headerBasic(p.username, p.password)
	status, raw, err := doRequest(ctx, p.client, http.MethodGet, p.baseURL+"/orders/"+url.PathEscape(providerPaymentID), header, nil)
	if err != nil {
		return Callback{}, fmt.Errorf("overpay: check: %w", err)
	}
	if status != http.StatusOK {
		return Callback{}, fmt.Errorf("overpay: check %s", statusSnippet(status, raw))
	}
	var parsed struct {
		overpayOrder
		Orders []overpayOrder `json:"orders"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&parsed); err != nil {
		return Callback{}, fmt.Errorf("overpay: decode check: %w", err)
	}
	if parsed.ID != "" && parsed.ID != providerPaymentID {
		return Callback{}, fmt.Errorf("overpay: check order id mismatch: got %q want %q", parsed.ID, providerPaymentID)
	}
	matched, found := overpayOrder{}, false
	for _, order := range parsed.Orders {
		if order.ID == providerPaymentID {
			matched, found = order, true
			break
		}
	}
	statusValue := strings.ToLower(strings.TrimSpace(parsed.Status))
	amount := anyString(parsed.Amount)
	currency := strings.ToUpper(strings.TrimSpace(parsed.Currency))
	if statusValue == "" {
		if !found {
			return Callback{}, fmt.Errorf("overpay: check response does not identify order %q", providerPaymentID)
		}
		statusValue = strings.ToLower(strings.TrimSpace(matched.Status))
		amount = anyString(matched.Amount)
		currency = strings.ToUpper(strings.TrimSpace(matched.Currency))
	} else if found {
		if amount == "" {
			amount = anyString(matched.Amount)
		}
		if currency == "" {
			currency = strings.ToUpper(strings.TrimSpace(matched.Currency))
		}
	} else if len(parsed.Orders) > 0 {
		return Callback{}, fmt.Errorf("overpay: check response lists orders without requested order %q", providerPaymentID)
	}
	return Callback{
		ProviderPaymentID: providerPaymentID,
		Status:            statusValue,
		Paid:              statusValue == "charged",
		Amount:            amount,
		Currency:          currency,
	}, nil
}
