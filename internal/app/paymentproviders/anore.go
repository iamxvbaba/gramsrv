package paymentproviders

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// Anore is a RUB acquirer. Outbound requests and callbacks are signed
// HMAC-SHA256 (hex) over the raw body; the signature rides in Anore-Signature.
type Anore struct {
	apiKey, secretKey, shopID, baseURL string
	client                             *http.Client
}

func (p *Anore) ID() string          { return "anore" }
func (p *Anore) DisplayName() string { return "Anore" }
func (p *Anore) Kind() Kind          { return KindFiat }
func (p *Anore) Currency() string    { return "RUB" }

func (p *Anore) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	body := map[string]any{
		"amount":      jsonNumberString(req.Amount),
		"currency":    "RUB",
		"description": req.Description,
		"orderId":     req.OrderID,
	}
	if p.shopID != "" {
		body["shopId"] = p.shopID
	}
	if req.CallbackURL != "" {
		body["callbackUrl"] = req.CallbackURL
	}
	serialized, err := marshalCompact(body)
	if err != nil {
		return Charge{}, err
	}
	header := headerBearer(p.apiKey)
	if p.secretKey != "" {
		header.Set("Anore-Signature", hmacSHA256Hex([]byte(p.secretKey), []byte(serialized)))
	}
	status, raw, err := doRequest(ctx, p.client, http.MethodPost, p.baseURL+"/payments", header, []byte(serialized))
	if err != nil {
		return Charge{}, fmt.Errorf("anore: create: %w", err)
	}
	if status != http.StatusOK {
		return Charge{}, fmt.Errorf("anore: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		Success    bool   `json:"success"`
		ID         string `json:"id"`
		PaymentURL string `json:"paymentUrl"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("anore: decode: %w", err)
	}
	if !parsed.Success || parsed.ID == "" || parsed.PaymentURL == "" {
		return Charge{}, fmt.Errorf("anore: rejected: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: parsed.ID, PayURL: parsed.PaymentURL}, nil
}

func (p *Anore) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	signature := header.Get("Anore-Signature")
	if signature == "" || !constantTimeEqualFold(hmacSHA256Hex([]byte(p.secretKey), body), signature) {
		return Callback{}, fmt.Errorf("anore: invalid signature")
	}
	var parsed struct {
		Event     string      `json:"event"`
		Status    string      `json:"status"`
		ID        string      `json:"id"`
		OrderID   string      `json:"orderId"`
		Paid      bool        `json:"paid"`
		Amount    json.Number `json:"amount"`
		RubAmount json.Number `json:"rubAmount"`
		Currency  string      `json:"currency"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Callback{}, fmt.Errorf("anore: decode callback: %w", err)
	}
	paid := parsed.Event == "payment.succeeded" || parsed.Status == "paid" || parsed.Paid
	status := firstNonEmpty(parsed.Event, parsed.Status)
	if status == "" && paid {
		status = "paid"
	}
	return Callback{
		ProviderPaymentID: parsed.ID, Status: status, Paid: paid,
		Amount: firstNonEmpty(parsed.Amount.String(), parsed.RubAmount.String()), Currency: strings.ToUpper(parsed.Currency),
	}, nil
}

var _ = strconv.Itoa
