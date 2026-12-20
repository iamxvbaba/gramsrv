package paymentproviders

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"strings"
)

// WATA is a RUB acquirer. Callbacks are signed with RSA PKCS#1 v1.5 over
// SHA-512 of the raw body; the operator supplies WATA's PEM public key.
type WATA struct {
	accessToken, baseURL, publicKeyPEM string
	publicKey                          *rsa.PublicKey
	client                             *http.Client
}

func (p *WATA) ID() string          { return "wata" }
func (p *WATA) DisplayName() string { return "WATA" }
func (p *WATA) Kind() Kind          { return KindFiat }
func (p *WATA) Currency() string    { return "RUB" }

func (p *WATA) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	body := map[string]any{
		"amount":      jsonNumberString(req.Amount),
		"currency":    "RUB",
		"description": req.Description,
		"orderId":     req.OrderID,
	}
	if req.ReturnURL != "" {
		body["successRedirectUrl"] = req.ReturnURL
		body["failRedirectUrl"] = req.ReturnURL
	}
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"/links", headerBearer(p.accessToken), body)
	if err != nil {
		return Charge{}, fmt.Errorf("wata: create: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return Charge{}, fmt.Errorf("wata: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		ID   string `json:"id"`
		URL  string `json:"url"`
		Link string `json:"paymentUrl"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("wata: decode: %w", err)
	}
	payURL := firstNonEmpty(parsed.URL, parsed.Link)
	if parsed.ID == "" || payURL == "" {
		return Charge{}, fmt.Errorf("wata: incomplete response: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: parsed.ID, PayURL: payURL}, nil
}

func (p *WATA) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	if p.publicKey == nil {
		return Callback{}, fmt.Errorf("wata: public key is not configured")
	}
	signature := header.Get("X-Signature")
	if signature == "" {
		return Callback{}, fmt.Errorf("wata: missing signature")
	}
	sigBytes, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return Callback{}, fmt.Errorf("wata: decode signature: %w", err)
	}
	digest := sha512.Sum512(body)
	if err := rsa.VerifyPKCS1v15(p.publicKey, crypto.SHA512, digest[:], sigBytes); err != nil {
		return Callback{}, fmt.Errorf("wata: invalid signature")
	}
	var parsed struct {
		OrderID           string `json:"orderId"`
		PaymentLinkID     string `json:"paymentLinkId"`
		ID                string `json:"id"`
		TransactionID     string `json:"transactionId"`
		TransactionStatus string `json:"transactionStatus"`
		Amount            any    `json:"amount"`
		Currency          string `json:"currency"`
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&parsed); err != nil {
		return Callback{}, fmt.Errorf("wata: decode callback: %w", err)
	}
	status := strings.ToLower(strings.TrimSpace(parsed.TransactionStatus))
	return Callback{
		ProviderPaymentID: firstNonEmpty(parsed.PaymentLinkID, parsed.ID, parsed.TransactionID),
		Status:            status,
		Paid:              status == "paid",
		Amount:            anyString(parsed.Amount),
		Currency:          strings.ToUpper(strings.TrimSpace(parsed.Currency)),
	}, nil
}

func parseRSAPublicKeyPEM(pemData string) (*rsa.PublicKey, error) {
	block, _ := pem.Decode([]byte(pemData))
	if block == nil {
		return nil, fmt.Errorf("no PEM block")
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		if cert, certErr := x509.ParseCertificate(block.Bytes); certErr == nil {
			if rsaKey, ok := cert.PublicKey.(*rsa.PublicKey); ok {
				return rsaKey, nil
			}
		}
		return nil, err
	}
	rsaKey, ok := key.(*rsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("not an RSA public key")
	}
	return rsaKey, nil
}
