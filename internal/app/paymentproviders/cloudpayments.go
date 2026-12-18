package paymentproviders

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// CloudPayments is a RUB card acquirer (Basic auth). The callback is signed with
// base64 HMAC-SHA256 over the raw body (or its plus-decoded form).
type CloudPayments struct {
	publicID, apiSecret, baseURL, currency string
	client                                 *http.Client
}

func (p *CloudPayments) ID() string          { return "cloudpayments" }
func (p *CloudPayments) DisplayName() string { return "CloudPayments" }
func (p *CloudPayments) Kind() Kind          { return KindFiat }
func (p *CloudPayments) Currency() string    { return p.currency }

func (p *CloudPayments) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	body := map[string]any{
		"Amount":      jsonNumberString(req.Amount),
		"Currency":    p.currency,
		"Description": req.Description,
		"InvoiceId":   req.OrderID,
		"JsonData":    map[string]any{"token": req.Token},
	}
	if req.BuyerUserID != 0 {
		body["AccountId"] = fmt.Sprintf("%d", req.BuyerUserID)
	}
	if req.BuyerEmail != "" {
		body["Email"] = req.BuyerEmail
	}
	if req.ReturnURL != "" {
		body["SuccessRedirectUrl"] = req.ReturnURL
		body["FailRedirectUrl"] = req.ReturnURL
	}
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/orders/create", headerBasic(p.publicID, p.apiSecret), body)
	if err != nil {
		return Charge{}, fmt.Errorf("cloudpayments: create: %w", err)
	}
	if status != http.StatusOK {
		return Charge{}, fmt.Errorf("cloudpayments: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		Success bool `json:"Success"`
		Model   struct {
			URL string `json:"Url"`
			ID  string `json:"Id"`
		} `json:"Model"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("cloudpayments: decode: %w", err)
	}
	if !parsed.Success || parsed.Model.URL == "" {
		return Charge{}, fmt.Errorf("cloudpayments: rejected: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: req.OrderID, PayURL: parsed.Model.URL}, nil
}

func (p *CloudPayments) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	signature := firstNonEmpty(header.Get("X-Content-HMAC"), header.Get("Content-HMAC"))
	if signature == "" || !verifyCloudPaymentsHMAC(signature, body, p.apiSecret) {
		return Callback{}, fmt.Errorf("cloudpayments: invalid signature")
	}
	fields := parseCallbackFields(body)
	status := strings.TrimSpace(fields["Status"])
	// Only a captured (Completed) payment settles. Authorized is the two-stage
	// DMS authorization state and waits for confirmation (Completed).
	paid := strings.EqualFold(status, "Completed")
	return Callback{
		ProviderPaymentID: firstNonEmpty(fields["InvoiceId"], fields["invoice_id"]), Status: status, Paid: paid,
		Amount: fields["Amount"], Currency: strings.ToUpper(fields["Currency"]),
	}, nil
}

// Check re-reads the authoritative payment state from CloudPayments via the
// documented payments/find API. It is used by the settlement service in
// addition to the HMAC-verified callback so that a callback payload alone can
// never mark an intent paid.
func (p *CloudPayments) Check(ctx context.Context, providerPaymentID string) (Callback, error) {
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/payments/find",
		headerBasic(p.publicID, p.apiSecret), map[string]any{"InvoiceId": providerPaymentID})
	if err != nil {
		return Callback{}, fmt.Errorf("cloudpayments: check: %w", err)
	}
	if status != http.StatusOK {
		return Callback{}, fmt.Errorf("cloudpayments: check: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		Success bool   `json:"Success"`
		Message string `json:"Message"`
		Model   *struct {
			InvoiceID string      `json:"InvoiceId"`
			Status    string      `json:"Status"`
			Amount    json.Number `json:"Amount"`
			Currency  string      `json:"Currency"`
		} `json:"Model"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Callback{}, fmt.Errorf("cloudpayments: check decode: %w", err)
	}
	if !parsed.Success {
		// The documented response for an unknown order is
		// {"Success":false,"Message":"Not found"}. Treat it as not paid rather
		// than a retryable gateway failure.
		if strings.Contains(strings.ToLower(strings.TrimSpace(parsed.Message)), "not found") {
			return Callback{ProviderPaymentID: providerPaymentID}, nil
		}
		return Callback{}, fmt.Errorf("cloudpayments: check rejected: %s", snippet(raw))
	}
	if parsed.Model == nil {
		return Callback{ProviderPaymentID: providerPaymentID}, nil
	}
	if invoiceID := strings.TrimSpace(parsed.Model.InvoiceID); invoiceID != "" && invoiceID != providerPaymentID {
		return Callback{}, fmt.Errorf("cloudpayments: check invoice mismatch: got %q want %q", invoiceID, providerPaymentID)
	}
	orderStatus := strings.TrimSpace(parsed.Model.Status)
	paid := strings.EqualFold(orderStatus, "Completed")
	return Callback{
		ProviderPaymentID: providerPaymentID,
		Status:            orderStatus,
		Paid:              paid,
		Amount:            parsed.Model.Amount.String(),
		Currency:          strings.ToUpper(strings.TrimSpace(parsed.Model.Currency)),
	}, nil
}

func verifyCloudPaymentsHMAC(signature string, body []byte, secret string) bool {
	calc := func(data []byte) string {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(data)
		return base64.StdEncoding.EncodeToString(mac.Sum(nil))
	}
	if hmac.Equal([]byte(calc(body)), []byte(signature)) {
		return true
	}
	if decoded, err := url.QueryUnescape(string(body)); err == nil {
		return hmac.Equal([]byte(calc([]byte(decoded))), []byte(signature))
	}
	return false
}

var _ StatusChecker = (*CloudPayments)(nil)

var _ = strings.TrimSpace
