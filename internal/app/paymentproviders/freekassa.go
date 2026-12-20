package paymentproviders

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"strconv"
	"strings"
)

// Freekassa is a RUB acquirer. API mode signs the create request with
// HMAC-SHA256; the guard webhook is signed MD5 and only ever arrives on success.
type Freekassa struct {
	shopID, apiKey, secret2, baseURL, currency string
	paymentSystemID, email, ip                 string
	client                                     *http.Client
}

func (p *Freekassa) ID() string          { return "freekassa" }
func (p *Freekassa) DisplayName() string { return "Freekassa" }
func (p *Freekassa) Kind() Kind          { return KindFiat }
func (p *Freekassa) Currency() string    { return p.currency }

func (p *Freekassa) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	paymentSystem := firstNonEmpty(p.paymentSystemID, "44")
	params := map[string]any{
		"shopId":    p.shopID,
		"nonce":     strconv.FormatInt(rand.Int63(), 10),
		"paymentId": req.OrderID,
		"i":         paymentSystem,
		"email":     firstNonEmpty(p.email, fmt.Sprintf("%d@telegram.org", req.BuyerUserID)),
		"ip":        firstNonEmpty(p.ip, "127.0.0.1"),
		"amount":    req.Amount,
		"currency":  p.currency,
	}
	params["signature"] = fkSignature(p.apiKey, params)
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/orders/create", nil, params)
	if err != nil {
		return Charge{}, fmt.Errorf("freekassa: create: %w", err)
	}
	if status != http.StatusOK {
		return Charge{}, fmt.Errorf("freekassa: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		Location string `json:"location"`
		Type     string `json:"type"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("freekassa: decode: %w", err)
	}
	if parsed.Location == "" {
		return Charge{}, fmt.Errorf("freekassa: no location: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: req.OrderID, PayURL: parsed.Location}, nil
}

func (p *Freekassa) VerifyCallback(_ http.Header, body []byte) (Callback, error) {
	fields := parseCallbackFields(body)
	orderID := fields["MERCHANT_ORDER_ID"]
	amount := fields["AMOUNT"]
	sign := fields["SIGN"]
	expected := md5Hex(p.shopID + ":" + normalizeIntegerAmount(amount) + ":" + p.secret2 + ":" + orderID)
	if !constantTimeEqualFold(expected, sign) {
		return Callback{}, fmt.Errorf("freekassa: invalid signature")
	}
	return Callback{ProviderPaymentID: orderID, Status: "success", Paid: true, Amount: amount, Currency: "RUB"}, nil
}

// normalizeIntegerAmount renders a whole-ruble amount without a trailing ".0",
// matching Freekassa's signature string.
func normalizeIntegerAmount(amount string) string {
	amount = strings.TrimSpace(amount)
	if strings.HasSuffix(amount, ".00") {
		return strings.TrimSuffix(amount, ".00")
	}
	if value, err := strconv.ParseFloat(amount, 64); err == nil && value == float64(int64(value)) {
		return strconv.FormatInt(int64(value), 10)
	}
	return amount
}
