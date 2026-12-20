package paymentproviders

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// TabPay is a RUB acquirer. Amounts are integer kopecks; the callback signs
// "<timestamp>.<raw body>" with HMAC-SHA256.
type TabPay struct {
	apiKey, webhookSecret, baseURL string
	client                         *http.Client
}

func (p *TabPay) ID() string          { return "tabpay" }
func (p *TabPay) DisplayName() string { return "TabPay" }
func (p *TabPay) Kind() Kind          { return KindFiat }
func (p *TabPay) Currency() string    { return "RUB" }

func (p *TabPay) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	header := http.Header{"Content-Type": []string{"application/json"}, "X-Api-Key": []string{p.apiKey}}
	body := map[string]any{
		"orderId":       req.OrderID,
		"amountKopecks": decimalMinor(req.Amount),
		"description":   req.Description,
	}
	if req.ReturnURL != "" {
		body["successUrl"] = req.ReturnURL
		body["failUrl"] = req.ReturnURL
	}
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/v1/payments", header, body)
	if err != nil {
		return Charge{}, fmt.Errorf("tabpay: create: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return Charge{}, fmt.Errorf("tabpay: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		ID     string `json:"id"`
		PayURL string `json:"payUrl"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("tabpay: decode: %w", err)
	}
	if parsed.ID == "" || parsed.PayURL == "" {
		return Charge{}, fmt.Errorf("tabpay: incomplete response: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: parsed.ID, PayURL: parsed.PayURL}, nil
}

func (p *TabPay) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	timestamp := header.Get("X-Timestamp")
	signature := header.Get("X-Signature-V2")
	ts, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return Callback{}, fmt.Errorf("tabpay: missing timestamp")
	}
	if delta := int64(providerNow()) - ts; delta > 300 || delta < -300 {
		return Callback{}, fmt.Errorf("tabpay: stale timestamp")
	}
	expected := hmacSHA256Hex([]byte(p.webhookSecret), append([]byte(timestamp+"."), body...))
	if signature == "" || !constantTimeEqualFold(expected, signature) {
		return Callback{}, fmt.Errorf("tabpay: invalid signature")
	}
	var parsed struct {
		ID            string `json:"id"`
		OrderID       string `json:"orderId"`
		Status        string `json:"status"`
		AmountKopecks int64  `json:"amountKopecks"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Callback{}, fmt.Errorf("tabpay: decode callback: %w", err)
	}
	status := strings.ToUpper(strings.TrimSpace(parsed.Status))
	return Callback{
		ProviderPaymentID: parsed.ID, Status: status, Paid: status == "SUCCESS",
		Amount: formatMinor("RUB", parsed.AmountKopecks), Currency: "RUB",
	}, nil
}
