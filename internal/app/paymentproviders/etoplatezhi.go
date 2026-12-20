package paymentproviders

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// Etoplatezhi has no create API: the checkout is a signed GET URL and the
// callback carries an HMAC-SHA512 (base64) signature inside the JSON body.
type Etoplatezhi struct {
	projectID, secretKey, baseURL, currency string
}

func (p *Etoplatezhi) ID() string          { return "etoplatezhi" }
func (p *Etoplatezhi) DisplayName() string { return "Etoplatezhi" }
func (p *Etoplatezhi) Kind() Kind          { return KindFiat }
func (p *Etoplatezhi) Currency() string    { return p.currency }

func etoplatezhiSign(secretKey string, payload map[string]any) string {
	entries := make([]string, 0, len(payload))
	flattenSignEntries("", payload, &entries)
	sort.Strings(entries)
	mac := hmacSHA512Hex([]byte(secretKey), []byte(strings.Join(entries, ";")))
	raw, _ := hexDecode(mac)
	return base64.StdEncoding.EncodeToString(raw)
}

func flattenSignEntries(prefix string, value any, out *[]string) {
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			if key == "signature" || key == "frame_mode" {
				continue
			}
			full := key
			if prefix != "" {
				full = prefix + ":" + key
			}
			flattenSignEntries(full, child, out)
		}
	case []any:
		if len(typed) == 0 {
			return
		}
		*out = append(*out, prefix+":"+anyString(typed))
	case bool:
		flag := "0"
		if typed {
			flag = "1"
		}
		*out = append(*out, prefix+":"+flag)
	case nil:
		return
	default:
		*out = append(*out, prefix+":"+anyString(typed))
	}
}

func (p *Etoplatezhi) Create(_ context.Context, req ChargeRequest) (Charge, error) {
	params := map[string]any{
		"project_id":       p.projectID,
		"payment_id":       req.OrderID,
		"payment_amount":   decimalMinor(req.Amount),
		"payment_currency": p.currency,
		"customer_id":      fmt.Sprintf("%d", req.BuyerUserID),
	}
	if req.Description != "" {
		params["payment_description"] = req.Description
	}
	if req.CallbackURL != "" {
		params["merchant_callback_url"] = req.CallbackURL
	}
	params["signature"] = etoplatezhiSign(p.secretKey, params)
	query := url.Values{}
	for key, value := range params {
		query.Set(key, anyString(value))
	}
	return Charge{ProviderPaymentID: req.OrderID, PayURL: p.baseURL + "?" + query.Encode()}, nil
}

func (p *Etoplatezhi) VerifyCallback(_ http.Header, body []byte) (Callback, error) {
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return Callback{}, fmt.Errorf("etoplatezhi: decode callback: %w", err)
	}
	received, _ := payload["signature"].(string)
	if received == "" || !constantTimeEqualFold(received, etoplatezhiSign(p.secretKey, payload)) {
		return Callback{}, fmt.Errorf("etoplatezhi: invalid signature")
	}
	payment, _ := payload["payment"].(map[string]any)
	if payment == nil {
		return Callback{}, fmt.Errorf("etoplatezhi: missing payment")
	}
	status := anyString(payment["status"])
	sum, _ := payment["sum"].(map[string]any)
	currency := strings.ToUpper(anyString(sum["currency"]))
	amount := ""
	if currency != "" {
		amount = formatMinor(currency, asInt64(sum["amount"]))
	}
	return Callback{
		ProviderPaymentID: anyString(payment["id"]), Status: status, Paid: status == "success",
		Amount: amount, Currency: currency,
	}, nil
}
