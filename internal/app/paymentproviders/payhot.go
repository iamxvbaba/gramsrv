package paymentproviders

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// PayHot is a RUB acquirer (v2). Amounts are integer kopecks; the callback
// signs "<timestamp>.<raw body>" with HMAC-SHA256, accepting the current or the
// previous secret.
type PayHot struct {
	apiKey, webhookSecret, previousSecret, baseURL, method string
	client                                                 *http.Client
}

func (p *PayHot) ID() string          { return "payhot" }
func (p *PayHot) DisplayName() string { return "PayHot" }
func (p *PayHot) Kind() Kind          { return KindFiat }
func (p *PayHot) Currency() string    { return "RUB" }

func (p *PayHot) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	method := firstNonEmpty(p.method, "sbp")
	body := map[string]any{
		"merchant_order_reference": req.OrderID,
		"amount_minor":             strconv.FormatInt(decimalMinor(req.Amount), 10),
		"currency":                 "RUB",
		"payment_method":           method,
		"customer":                 map[string]any{"id": fmt.Sprintf("user_%d", req.BuyerUserID)},
	}
	if req.ReturnURL != "" {
		body["success_return_url"] = req.ReturnURL
		body["failure_return_url"] = req.ReturnURL
	}
	header := headerBearer(p.apiKey)
	header.Set("Idempotency-Key", req.Token)
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/payments", header, body)
	if err != nil {
		return Charge{}, fmt.Errorf("payhot: create: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return Charge{}, fmt.Errorf("payhot: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		Payment struct {
			ID string `json:"id"`
		} `json:"payment"`
		Checkout struct {
			URL string `json:"url"`
		} `json:"checkout"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("payhot: decode: %w", err)
	}
	if parsed.Payment.ID == "" || parsed.Checkout.URL == "" {
		return Charge{}, fmt.Errorf("payhot: incomplete response: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: parsed.Payment.ID, PayURL: parsed.Checkout.URL}, nil
}

func (p *PayHot) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	timestamp, supplied, ok := parsePayHotSignature(header.Get("PayHot-Signature"))
	if !ok {
		return Callback{}, fmt.Errorf("payhot: malformed signature header")
	}
	ts, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return Callback{}, fmt.Errorf("payhot: bad timestamp")
	}
	if delta := int64(providerNow()) - ts; delta > 300 || delta < -300 {
		return Callback{}, fmt.Errorf("payhot: stale timestamp")
	}
	signed := append([]byte(timestamp+"."), body...)
	valid := false
	for _, secret := range []string{p.webhookSecret, p.previousSecret} {
		if secret == "" {
			continue
		}
		if constantTimeEqualFold(hmacSHA256Hex([]byte(secret), signed), supplied) {
			valid = true
		}
	}
	if !valid {
		return Callback{}, fmt.Errorf("payhot: invalid signature")
	}
	var parsed struct {
		EventType string `json:"event_type"`
		Data      struct {
			ID          string `json:"id"`
			Status      string `json:"status"`
			AmountMinor string `json:"amount_minor"`
			Currency    string `json:"currency"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Callback{}, fmt.Errorf("payhot: decode callback: %w", err)
	}
	status := strings.ToLower(strings.TrimSpace(parsed.Data.Status))
	currency := strings.ToUpper(parsed.Data.Currency)
	return Callback{
		ProviderPaymentID: parsed.Data.ID, Status: status, Paid: status == "succeeded",
		Amount: formatMinor(currency, asInt64(parsed.Data.AmountMinor)), Currency: currency,
	}, nil
}

func parsePayHotSignature(header string) (timestamp, signature string, ok bool) {
	for _, part := range strings.Split(header, ",") {
		key, value, found := strings.Cut(strings.TrimSpace(part), "=")
		if !found {
			continue
		}
		switch key {
		case "t":
			timestamp = value
		case "v2":
			signature = value
		}
	}
	return timestamp, signature, timestamp != "" && signature != ""
}
