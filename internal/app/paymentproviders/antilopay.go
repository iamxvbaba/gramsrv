package paymentproviders

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// Antilopay is a RUB acquirer using RSA (PKCS#1 v1.5 / SHA-256) request signing
// and a matching RSA-signed callback. The local order id is the settlement
// identifier, so ProviderPaymentID is the order id.
type Antilopay struct {
	projectID, secretID, currency, baseURL, productName, productType string
	privateKey, publicKey                                            string
	priv                                                             *rsa.PrivateKey
	pub                                                              *rsa.PublicKey
	client                                                           *http.Client
}

func (p *Antilopay) ID() string          { return "antilopay" }
func (p *Antilopay) DisplayName() string { return "Antilopay" }
func (p *Antilopay) Kind() Kind          { return KindFiat }
func (p *Antilopay) Currency() string    { return p.currency }

func (p *Antilopay) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	if p.priv == nil {
		return Charge{}, fmt.Errorf("antilopay: private key is not configured")
	}
	body := map[string]any{
		"project_identificator": p.projectID,
		"amount":                jsonNumberString(req.Amount),
		"order_id":              req.OrderID,
		"currency":              p.currency,
		"product_name":          p.productName,
		"product_type":          p.productType,
		"description":           req.Description,
	}
	if req.BuyerEmail != "" {
		body["customer"] = map[string]any{"email": req.BuyerEmail}
	} else if req.BuyerUserID != 0 {
		body["customer"] = map[string]any{"email": fmt.Sprintf("%d@telegram.org", req.BuyerUserID)}
	}
	if req.ReturnURL != "" {
		body["success_url"] = req.ReturnURL
		body["fail_url"] = req.ReturnURL
	}
	serialized, err := marshalCompact(body)
	if err != nil {
		return Charge{}, err
	}
	signature, err := rsaSignSHA256(p.priv, []byte(serialized))
	if err != nil {
		return Charge{}, fmt.Errorf("antilopay: sign: %w", err)
	}
	header := http.Header{
		"Content-Type":        []string{"application/json"},
		"X-Apay-Secret-Id":    []string{p.secretID},
		"X-Apay-Sign":         []string{signature},
		"X-Apay-Sign-Version": []string{"1"},
	}
	status, raw, err := doRequest(ctx, p.client, http.MethodPost, p.baseURL+"/api/v1/payment/create", header, []byte(serialized))
	if err != nil {
		return Charge{}, fmt.Errorf("antilopay: create: %w", err)
	}
	if status != http.StatusOK {
		return Charge{}, fmt.Errorf("antilopay: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		Code       json.Number `json:"code"`
		PaymentID  string      `json:"payment_id"`
		PaymentURL string      `json:"payment_url"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("antilopay: decode: %w", err)
	}
	if parsed.Code.String() != "0" || parsed.PaymentURL == "" {
		return Charge{}, fmt.Errorf("antilopay: rejected: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: req.OrderID, PayURL: parsed.PaymentURL}, nil
}

func (p *Antilopay) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	if p.pub == nil {
		return Callback{}, fmt.Errorf("antilopay: public key is not configured")
	}
	signature := header.Get("X-Apay-Callback")
	if signature == "" {
		return Callback{}, fmt.Errorf("antilopay: missing signature")
	}
	sigBytes, err := base64.StdEncoding.DecodeString(signature)
	if err != nil || !rsaVerifySHA256(p.pub, body, sigBytes) {
		return Callback{}, fmt.Errorf("antilopay: invalid signature")
	}
	var parsed struct {
		Type           string `json:"type"`
		OrderID        string `json:"order_id"`
		Status         string `json:"status"`
		OriginalAmount string `json:"original_amount"`
		Currency       string `json:"currency"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Callback{}, fmt.Errorf("antilopay: decode callback: %w", err)
	}
	status := strings.ToUpper(strings.TrimSpace(parsed.Status))
	return Callback{
		ProviderPaymentID: parsed.OrderID, Status: status, Paid: status == "SUCCESS",
		Amount: parsed.OriginalAmount, Currency: strings.ToUpper(parsed.Currency),
	}, nil
}
