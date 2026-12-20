package paymentproviders

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// ParityPay is a RUB acquirer. The callback signs the concatenated values of its
// sorted keys (number text preserved) with HMAC-SHA256.
type ParityPay struct {
	shopID, secretKey, callbackSecret, baseURL string
	client                                     *http.Client
}

func (p *ParityPay) ID() string          { return "paritypay" }
func (p *ParityPay) DisplayName() string { return "ParityPay" }
func (p *ParityPay) Kind() Kind          { return KindFiat }
func (p *ParityPay) Currency() string    { return "RUB" }

func (p *ParityPay) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	header := http.Header{
		"Content-Type": []string{"application/json"},
		"X-Shopid":     []string{p.shopID},
		"X-Secretkey":  []string{p.secretKey},
	}
	body := map[string]any{
		"order_id": req.OrderID,
		"amount":   jsonNumberString(req.Amount),
		"comment":  req.Description,
	}
	if req.ReturnURL != "" {
		body["success_url"] = req.ReturnURL
		body["fail_url"] = req.ReturnURL
	}
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/v2/invoice/create", header, body)
	if err != nil {
		return Charge{}, fmt.Errorf("paritypay: create: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return Charge{}, fmt.Errorf("paritypay: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		ID   string `json:"id"`
		Link string `json:"link"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("paritypay: decode: %w", err)
	}
	if parsed.ID == "" || parsed.Link == "" {
		return Charge{}, fmt.Errorf("paritypay: incomplete response: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: parsed.ID, PayURL: parsed.Link}, nil
}

func (p *ParityPay) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	signature := header.Get("X-SIGNATURE")
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var parsed map[string]any
	if err := decoder.Decode(&parsed); err != nil {
		return Callback{}, fmt.Errorf("paritypay: decode callback: %w", err)
	}
	expected := paritySign(p.callbackSecret, parsed)
	if signature == "" || !constantTimeEqualFold(expected, signature) {
		return Callback{}, fmt.Errorf("paritypay: invalid signature")
	}
	status := strings.ToUpper(anyString(parsed["status"]))
	return Callback{
		ProviderPaymentID: anyString(parsed["id"]), Status: status, Paid: status == "PAID",
		Amount: anyString(parsed["amount"]), Currency: "RUB",
	}, nil
}

func paritySign(secret string, payload map[string]any) string {
	keys := make([]string, 0, len(payload))
	for key := range payload {
		keys = append(keys, key)
	}
	sortStrings(keys)
	var sb strings.Builder
	for _, key := range keys {
		sb.WriteString(parityStringify(payload[key]))
	}
	return hmacSHA256Hex([]byte(secret), []byte(sb.String()))
}

func parityStringify(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case string:
		return typed
	case json.Number:
		return typed.String()
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case map[string]any, []any:
		serialized, err := marshalCompact(typed)
		if err != nil {
			return ""
		}
		return serialized
	default:
		return fmt.Sprintf("%v", typed)
	}
}
