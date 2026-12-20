package paymentproviders

import (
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

// Check re-reads the order; the Overpay callback is not signed.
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
		Status string `json:"status"`
		Orders []struct {
			Status string `json:"status"`
		} `json:"orders"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Callback{}, fmt.Errorf("overpay: decode check: %w", err)
	}
	statusValue := strings.ToLower(parsed.Status)
	if statusValue == "" && len(parsed.Orders) > 0 {
		statusValue = strings.ToLower(parsed.Orders[0].Status)
	}
	return Callback{ProviderPaymentID: providerPaymentID, Status: statusValue, Paid: statusValue == "charged"}, nil
}
