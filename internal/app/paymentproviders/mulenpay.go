package paymentproviders

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// MulenPay is a RUB acquirer authenticated with a bearer key and a SHA-1 body
// signature. The callback body signature is not trusted on its own: Check
// re-reads the payment from the API before crediting.
type MulenPay struct {
	apiKey, shopID, secretKey, baseURL string
	client                             *http.Client
}

func (p *MulenPay) ID() string          { return "mulenpay" }
func (p *MulenPay) DisplayName() string { return "MulenPay" }
func (p *MulenPay) Kind() Kind          { return KindFiat }
func (p *MulenPay) Currency() string    { return "RUB" }

func mulenPaySign(currency, amount, shopID, secretKey string) string {
	return sha1Hex(currency + amount + shopID + secretKey)
}

func (p *MulenPay) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	currency := "rub"
	body := map[string]any{
		"currency":    currency,
		"amount":      req.Amount,
		"uuid":        req.OrderID,
		"shopId":      p.shopID,
		"description": req.Description,
		"sign":        mulenPaySign(currency, req.Amount, p.shopID, p.secretKey),
	}
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/v2/payments", headerBearer(p.apiKey), body)
	if err != nil {
		return Charge{}, fmt.Errorf("mulenpay: create: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return Charge{}, fmt.Errorf("mulenpay: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		Success    bool   `json:"success"`
		ID         int64  `json:"id"`
		PaymentURL string `json:"paymentUrl"`
		Status     int    `json:"status"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("mulenpay: decode: %w", err)
	}
	if !parsed.Success || parsed.ID == 0 || parsed.PaymentURL == "" {
		return Charge{}, fmt.Errorf("mulenpay: rejected: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: strconv.FormatInt(parsed.ID, 10), PayURL: parsed.PaymentURL}, nil
}

func (p *MulenPay) VerifyCallback(_ http.Header, body []byte) (Callback, error) {
	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Callback{}, fmt.Errorf("mulenpay: decode callback: %w", err)
	}
	id := anyString(parsed["id"])
	statusValue := strings.ToLower(firstNonEmpty(anyString(parsed["payment_status"]), anyString(parsed["status"]), anyString(parsed["paymentStatus"])))
	return Callback{
		ProviderPaymentID: id, Status: statusValue, Paid: statusValue == "success",
		Amount: anyString(parsed["amount"]), Currency: strings.ToUpper(anyString(parsed["currency"])),
	}, nil
}

// Check re-reads the payment; the callback is only a trigger.
func (p *MulenPay) Check(ctx context.Context, providerPaymentID string) (Callback, error) {
	status, raw, err := doRequest(ctx, p.client, http.MethodGet, p.baseURL+"/v2/payments/"+url.PathEscape(providerPaymentID), headerBearer(p.apiKey), nil)
	if err != nil {
		return Callback{}, fmt.Errorf("mulenpay: check: %w", err)
	}
	if status != http.StatusOK {
		return Callback{}, fmt.Errorf("mulenpay: check %s", statusSnippet(status, raw))
	}
	var parsed struct {
		ID       int64       `json:"id"`
		Status   string      `json:"status"`
		Amount   json.Number `json:"amount"`
		Currency string      `json:"currency"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Callback{}, fmt.Errorf("mulenpay: decode check: %w", err)
	}
	statusValue := strings.ToLower(parsed.Status)
	return Callback{
		ProviderPaymentID: strconv.FormatInt(parsed.ID, 10), Status: statusValue, Paid: statusValue == "success",
		Amount: parsed.Amount.String(), Currency: strings.ToUpper(parsed.Currency),
	}, nil
}

func anyString(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case float64:
		return strconv.FormatInt(int64(typed), 10)
	case json.Number:
		return typed.String()
	case nil:
		return ""
	default:
		return fmt.Sprintf("%v", typed)
	}
}
