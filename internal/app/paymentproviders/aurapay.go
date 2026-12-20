package paymentproviders

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// AuraPay is a RUB acquirer. Invoices are created with an API key and shop id;
// the callback is signed HMAC-SHA256 over the values of its sorted keys.
type AuraPay struct {
	apiKey, shopID, secretKey, baseURL string
	client                             *http.Client
}

func (p *AuraPay) ID() string          { return "aurapay" }
func (p *AuraPay) DisplayName() string { return "AuraPay" }
func (p *AuraPay) Kind() Kind          { return KindFiat }
func (p *AuraPay) Currency() string    { return "RUB" }

func (p *AuraPay) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	header := http.Header{
		"Content-Type": []string{"application/json"},
		"X-ApiKey":     []string{p.apiKey},
		"X-ShopId":     []string{p.shopID},
	}
	body := map[string]any{
		"amount":   jsonNumberString(req.Amount),
		"order_id": req.OrderID,
		"comment":  req.Description,
	}
	if req.ReturnURL != "" {
		body["success_url"] = req.ReturnURL
		body["fail_url"] = req.ReturnURL
	}
	if req.CallbackURL != "" {
		body["callback_url"] = req.CallbackURL
	}
	if req.BuyerUserID != 0 {
		body["custom_fields"] = fmt.Sprintf("user_id=%d", req.BuyerUserID)
	}
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/invoice/create", header, body)
	if err != nil {
		return Charge{}, fmt.Errorf("aurapay: create: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return Charge{}, fmt.Errorf("aurapay: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		PaymentData struct {
			URL string `json:"url"`
		} `json:"payment_data"`
		ID        string `json:"id"`
		ExpiresAt int64  `json:"expires_at"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("aurapay: decode: %w", err)
	}
	if parsed.ID == "" || parsed.PaymentData.URL == "" {
		return Charge{}, fmt.Errorf("aurapay: incomplete response: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: parsed.ID, PayURL: parsed.PaymentData.URL, ExpiresAt: int(parsed.ExpiresAt)}, nil
}

func (p *AuraPay) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	signature := header.Get("X-SIGNATURE")
	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Callback{}, fmt.Errorf("aurapay: decode callback: %w", err)
	}
	expected := sortedValuesHMAC(p.secretKey, parsed)
	if signature == "" || !constantTimeEqualFold(expected, signature) {
		return Callback{}, fmt.Errorf("aurapay: invalid signature")
	}
	status := strings.ToUpper(anyString(parsed["status"]))
	return Callback{
		ProviderPaymentID: anyString(parsed["id"]), Status: status, Paid: status == "PAID",
		Amount: anyString(parsed["amount"]), Currency: "RUB",
	}, nil
}

// sortedValuesHMAC concatenates the values of the sorted keys (empty for null)
// and HMAC-SHA256s them, matching AuraPay and Etoplatezhi-style signatures.
func sortedValuesHMAC(secretKey string, payload map[string]any) string {
	keys := make([]string, 0, len(payload))
	for key := range payload {
		keys = append(keys, key)
	}
	sortStrings(keys)
	var sb strings.Builder
	for _, key := range keys {
		value := payload[key]
		if value == nil {
			continue
		}
		sb.WriteString(anyString(value))
	}
	return hmacSHA256Hex([]byte(secretKey), []byte(sb.String()))
}
