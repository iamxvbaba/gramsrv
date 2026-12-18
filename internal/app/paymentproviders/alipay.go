package paymentproviders

import (
	"bytes"
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Alipay is the Alipay merchant gateway using the precreate API: the server
// calls alipay.trade.precreate and returns a QR payload the buyer scans. All
// requests are signed and every asynchronous notification is verified with
// RSA2 (SHA256withRSA) over the sorted form parameters.
type Alipay struct {
	appID           string
	sellerID        string
	privateKey      *rsa.PrivateKey
	alipayPublicKey *rsa.PublicKey
	gatewayURL      string
	currency        string
	subject         string
	client          *http.Client
}

// AlipayConfig configures an Alipay provider.
type AlipayConfig struct {
	AppID           string
	SellerID        string
	PrivateKey      string
	AlipayPublicKey string
	GatewayURL      string
	Currency        string
	Subject         string
	HTTPClient      *http.Client
}

// NewAlipay builds an Alipay provider. It returns nil when the key material
// cannot be parsed, so the factory can skip the provider.
func NewAlipay(cfg AlipayConfig) *Alipay {
	priv, err := rsaPrivateKeyFromSetting(cfg.PrivateKey)
	if err != nil {
		return nil
	}
	pub, err := rsaPublicKeyFromSetting(cfg.AlipayPublicKey)
	if err != nil {
		return nil
	}
	gateway := strings.TrimSpace(cfg.GatewayURL)
	if gateway == "" {
		gateway = "https://openapi.alipay.com/gateway.do"
	}
	currency := strings.ToUpper(strings.TrimSpace(cfg.Currency))
	if currency == "" {
		currency = "CNY"
	}
	subject := strings.TrimSpace(cfg.Subject)
	if subject == "" {
		subject = "Top-up"
	}
	client := cfg.HTTPClient
	if client == nil {
		client = newHTTPClient()
	}
	return &Alipay{
		appID: cfg.AppID, sellerID: strings.TrimSpace(cfg.SellerID), privateKey: priv, alipayPublicKey: pub,
		gatewayURL: gateway, currency: currency, subject: subject, client: client,
	}
}

func (p *Alipay) ID() string          { return "alipay" }
func (p *Alipay) DisplayName() string { return "Alipay" }
func (p *Alipay) Kind() Kind          { return KindFiat }
func (p *Alipay) Currency() string    { return p.currency }

// alipaySignContent builds the "k=v&k=v" string over the non-empty parameters
// with sorted keys, which is what RSA2 signs (both outbound and inbound).
func alipaySignContent(params map[string]string) string {
	keys := make([]string, 0, len(params))
	for key, value := range params {
		if value != "" {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+params[key])
	}
	return strings.Join(parts, "&")
}

// alipayTimestamp is the "2006-01-02 15:04:05" wall clock in GMT+8 Alipay expects.
func alipayTimestamp() string {
	return time.Now().In(time.FixedZone("CST", 8*3600)).Format("2006-01-02 15:04:05")
}

func (p *Alipay) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	bizContent, err := marshalCompact(map[string]string{
		"out_trade_no": req.OrderID,
		"total_amount": req.Amount,
		"subject":      p.subject,
	})
	if err != nil {
		return Charge{}, err
	}
	params := map[string]string{
		"app_id":      p.appID,
		"method":      "alipay.trade.precreate",
		"format":      "JSON",
		"charset":     "utf-8",
		"sign_type":   "RSA2",
		"timestamp":   alipayTimestamp(),
		"version":     "1.0",
		"biz_content": bizContent,
	}
	if req.CallbackURL != "" {
		params["notify_url"] = req.CallbackURL
	}
	signature, err := rsaSignSHA256(p.privateKey, []byte(alipaySignContent(params)))
	if err != nil {
		return Charge{}, fmt.Errorf("alipay: sign: %w", err)
	}
	params["sign"] = signature
	form := url.Values{}
	for key, value := range params {
		form.Set(key, value)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.gatewayURL, bytes.NewReader([]byte(form.Encode())))
	if err != nil {
		return Charge{}, err
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded;charset=utf-8")
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return Charge{}, fmt.Errorf("alipay: precreate: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Charge{}, fmt.Errorf("alipay: read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return Charge{}, fmt.Errorf("alipay: status %d: %s", resp.StatusCode, snippet(body))
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return Charge{}, fmt.Errorf("alipay: decode response: %w", err)
	}
	raw, ok := envelope["alipay_trade_precreate_response"]
	if !ok {
		return Charge{}, fmt.Errorf("alipay: unexpected response: %s", snippet(body))
	}
	var parsed struct {
		Code       string `json:"code"`
		Msg        string `json:"msg"`
		SubMsg     string `json:"sub_msg"`
		OutTradeNo string `json:"out_trade_no"`
		QRCode     string `json:"qr_code"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("alipay: decode result: %w", err)
	}
	if parsed.Code != "10000" || parsed.QRCode == "" {
		return Charge{}, fmt.Errorf("alipay: precreate rejected: %s", snippet(raw))
	}
	return Charge{ProviderPaymentID: firstNonEmpty(parsed.OutTradeNo, req.OrderID), QRPayload: parsed.QRCode}, nil
}

// CallbackAckBody is Alipay's required asynchronous-notification
// acknowledgement; any other 200 body is treated as undelivered and retried.
func (p *Alipay) CallbackAckBody() string { return "success" }

func (p *Alipay) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	_ = header
	values, err := url.ParseQuery(string(body))
	if err != nil {
		return Callback{}, fmt.Errorf("alipay: decode callback: %w", err)
	}
	params := make(map[string]string, len(values))
	for key, list := range values {
		if len(list) > 0 {
			params[key] = list[0]
		}
	}
	signature := params["sign"]
	if signature == "" {
		return Callback{}, fmt.Errorf("alipay: missing signature")
	}
	delete(params, "sign")
	delete(params, "sign_type")
	sig, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return Callback{}, fmt.Errorf("alipay: decode signature: %w", err)
	}
	if !rsaVerifySHA256(p.alipayPublicKey, []byte(alipaySignContent(params)), sig) {
		return Callback{}, fmt.Errorf("alipay: invalid signature")
	}
	// Alipay's global public key verifies a notification for any app, so the
	// merchant identity must be checked too: otherwise a buyer who also holds
	// an Alipay app could have a validly signed TRADE_SUCCESS delivered for a
	// payment that went to themselves.
	if params["app_id"] != p.appID {
		return Callback{}, fmt.Errorf("alipay: notification app_id mismatch")
	}
	if p.sellerID != "" && params["seller_id"] != p.sellerID {
		return Callback{}, fmt.Errorf("alipay: notification seller_id mismatch")
	}
	status := strings.ToUpper(strings.TrimSpace(params["trade_status"]))
	paid := status == "TRADE_SUCCESS" || status == "TRADE_FINISHED"
	return Callback{
		ProviderPaymentID: params["out_trade_no"],
		Status:            status,
		Paid:              paid,
		Amount:            params["total_amount"],
		Currency:          p.currency,
	}, nil
}
