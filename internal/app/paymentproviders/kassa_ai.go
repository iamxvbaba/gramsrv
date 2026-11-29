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

// KassaAI is a white-label Freekassa: same API and guard webhook, different
// credentials.
type KassaAI struct {
	shopID, apiKey, secret2, baseURL, currency string
	paymentSystemID                            string
	client                                     *http.Client
}

func (p *KassaAI) ID() string          { return "kassa_ai" }
func (p *KassaAI) DisplayName() string { return "Kassa AI" }
func (p *KassaAI) Kind() Kind          { return KindFiat }
func (p *KassaAI) Currency() string    { return p.currency }

func (p *KassaAI) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	params := map[string]any{
		"shopId":    p.shopID,
		"nonce":     strconv.FormatInt(rand.Int63(), 10),
		"paymentId": req.OrderID,
		"i":         firstNonEmpty(p.paymentSystemID, "44"),
		"email":     fmt.Sprintf("%d@telegram.org", req.BuyerUserID),
		"ip":        "127.0.0.1",
		"amount":    req.Amount,
		"currency":  p.currency,
	}
	if req.ReturnURL != "" {
		params["success_url"] = req.ReturnURL
		params["fail_url"] = req.ReturnURL
	}
	if req.CallbackURL != "" {
		params["notification_url"] = req.CallbackURL
	}
	params["signature"] = fkSignature(p.apiKey, params)
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/orders/create", nil, params)
	if err != nil {
		return Charge{}, fmt.Errorf("kassa_ai: create: %w", err)
	}
	if status != http.StatusOK {
		return Charge{}, fmt.Errorf("kassa_ai: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		Location string `json:"location"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("kassa_ai: decode: %w", err)
	}
	if parsed.Location == "" {
		return Charge{}, fmt.Errorf("kassa_ai: no location: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: req.OrderID, PayURL: parsed.Location}, nil
}

func (p *KassaAI) VerifyCallback(_ http.Header, body []byte) (Callback, error) {
	fields := parseCallbackFields(body)
	orderID := fields["MERCHANT_ORDER_ID"]
	amount := fields["AMOUNT"]
	sign := fields["SIGN"]
	expected := md5Hex(p.shopID + ":" + normalizeIntegerAmount(amount) + ":" + p.secret2 + ":" + orderID)
	if !strings.EqualFold(expected, sign) {
		return Callback{}, fmt.Errorf("kassa_ai: invalid signature")
	}
	return Callback{ProviderPaymentID: orderID, Status: "success", Paid: true, Amount: amount, Currency: "RUB"}, nil
}
