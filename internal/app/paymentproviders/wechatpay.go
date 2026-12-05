package paymentproviders

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// WeChatPay is WeChat Pay APIv3 (Native). A charge is created with a
// merchant-signed request and returns a code_url the buyer scans; the
// asynchronous notification is verified against the platform certificate and
// its resource decrypted with AES-256-GCM using the APIv3 key.
type WeChatPay struct {
	mchID          string
	appID          string
	serialNo       string
	privateKey     *rsa.PrivateKey
	apiV3Key       []byte
	platformKey    *rsa.PublicKey
	platformSerial string
	baseURL        string
	currency       string
	client         *http.Client
}

// WeChatPayConfig configures a WeChat Pay provider.
type WeChatPayConfig struct {
	MchID        string
	AppID        string
	SerialNo     string
	PrivateKey   string
	APIV3Key     string
	PlatformCert string
	BaseURL      string
	Currency     string
	HTTPClient   *http.Client
}

// NewWeChatPay builds a WeChat Pay provider. It returns nil when the key
// material cannot be parsed or the APIv3 key is not 32 bytes, so the factory
// can skip the provider.
func NewWeChatPay(cfg WeChatPayConfig) *WeChatPay {
	priv, err := rsaPrivateKeyFromSetting(cfg.PrivateKey)
	if err != nil {
		return nil
	}
	pub, err := rsaPublicKeyFromSetting(cfg.PlatformCert)
	if err != nil {
		return nil
	}
	apiV3Key := []byte(cfg.APIV3Key)
	if len(apiV3Key) != 32 {
		return nil
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = "https://api.mch.weixin.qq.com"
	}
	currency := strings.ToUpper(strings.TrimSpace(cfg.Currency))
	if currency == "" {
		currency = "CNY"
	}
	client := cfg.HTTPClient
	if client == nil {
		client = newHTTPClient()
	}
	return &WeChatPay{
		mchID: cfg.MchID, appID: cfg.AppID, serialNo: cfg.SerialNo, privateKey: priv,
		apiV3Key: apiV3Key, platformKey: pub, platformSerial: wechatCertSerial(cfg.PlatformCert),
		baseURL: base, currency: currency, client: client,
	}
}

// wechatCertSerial returns the uppercase hex serial of a platform certificate
// PEM, or "" when the setting is a bare public key rather than a certificate.
func wechatCertSerial(raw string) string {
	material, err := decodeKeyMaterial(raw)
	if err != nil {
		return ""
	}
	block, _ := pem.Decode(material)
	if block == nil {
		return ""
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return ""
	}
	return strings.ToUpper(hex.EncodeToString(cert.SerialNumber.Bytes()))
}

func (p *WeChatPay) ID() string          { return "wechatpay" }
func (p *WeChatPay) DisplayName() string { return "WeChat Pay" }
func (p *WeChatPay) Kind() Kind          { return KindFiat }
func (p *WeChatPay) Currency() string    { return p.currency }

func wechatNonce() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(buf[:])
}

func (p *WeChatPay) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	minor, ok := parseMinor(req.Amount)
	if !ok || minor <= 0 {
		return Charge{}, fmt.Errorf("wechatpay: invalid amount %q", req.Amount)
	}
	description := strings.TrimSpace(req.Description)
	if description == "" {
		description = "Top-up"
	}
	amount := map[string]any{"total": minor}
	if p.currency != "" {
		amount["currency"] = p.currency
	}
	body := map[string]any{
		"appid":        p.appID,
		"mchid":        p.mchID,
		"description":  description,
		"out_trade_no": firstNonEmpty(req.OrderID, req.Token),
		"amount":       amount,
	}
	if req.CallbackURL != "" {
		body["notify_url"] = req.CallbackURL
	}
	payload, err := marshalCompact(body)
	if err != nil {
		return Charge{}, err
	}
	const path = "/v3/pay/transactions/native"
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := wechatNonce()
	message := "POST\n" + path + "\n" + timestamp + "\n" + nonce + "\n" + payload + "\n"
	signature, err := rsaSignSHA256(p.privateKey, []byte(message))
	if err != nil {
		return Charge{}, fmt.Errorf("wechatpay: sign: %w", err)
	}
	authorization := fmt.Sprintf(
		`WECHATPAY2-SHA256-RSA2048 mchid="%s",nonce_str="%s",signature="%s",timestamp="%s",serial_no="%s"`,
		p.mchID, nonce, signature, timestamp, p.serialNo)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+path, bytes.NewReader([]byte(payload)))
	if err != nil {
		return Charge{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Authorization", authorization)
	httpReq.Header.Set("User-Agent", "gramsrv/1.0")
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return Charge{}, fmt.Errorf("wechatpay: create: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Charge{}, fmt.Errorf("wechatpay: read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return Charge{}, fmt.Errorf("wechatpay: create status %d: %s", resp.StatusCode, snippet(respBody))
	}
	var parsed struct {
		CodeURL string `json:"code_url"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return Charge{}, fmt.Errorf("wechatpay: decode response: %w", err)
	}
	if parsed.CodeURL == "" {
		return Charge{}, fmt.Errorf("wechatpay: incomplete response: %s", snippet(respBody))
	}
	return Charge{ProviderPaymentID: firstNonEmpty(req.OrderID, req.Token), QRPayload: parsed.CodeURL}, nil
}

func (p *WeChatPay) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	signature := header.Get("Wechatpay-Signature")
	timestamp := header.Get("Wechatpay-Timestamp")
	nonce := header.Get("Wechatpay-Nonce")
	if signature == "" || timestamp == "" || nonce == "" {
		return Callback{}, fmt.Errorf("wechatpay: missing signature headers")
	}
	// Report a rotated platform certificate as such instead of the less
	// actionable "invalid signature" the RSA check would otherwise produce.
	if serial := header.Get("Wechatpay-Serial"); p.platformSerial != "" && serial != "" &&
		!strings.EqualFold(serial, p.platformSerial) {
		return Callback{}, fmt.Errorf("wechatpay: platform certificate serial mismatch (got %s, want %s)", serial, p.platformSerial)
	}
	sig, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return Callback{}, fmt.Errorf("wechatpay: decode signature: %w", err)
	}
	message := timestamp + "\n" + nonce + "\n" + string(body) + "\n"
	if !rsaVerifySHA256(p.platformKey, []byte(message), sig) {
		return Callback{}, fmt.Errorf("wechatpay: invalid signature")
	}
	var envelope struct {
		EventType string `json:"event_type"`
		Resource  struct {
			Algorithm      string `json:"algorithm"`
			Ciphertext     string `json:"ciphertext"`
			AssociatedData string `json:"associated_data"`
			Nonce          string `json:"nonce"`
		} `json:"resource"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return Callback{}, fmt.Errorf("wechatpay: decode callback: %w", err)
	}
	plaintext, err := p.decryptResource(envelope.Resource.Nonce, envelope.Resource.Ciphertext, envelope.Resource.AssociatedData)
	if err != nil {
		return Callback{}, err
	}
	var resource struct {
		OutTradeNo string `json:"out_trade_no"`
		TradeState string `json:"trade_state"`
		Amount     struct {
			Total    int64  `json:"total"`
			Currency string `json:"currency"`
		} `json:"amount"`
	}
	if err := json.Unmarshal(plaintext, &resource); err != nil {
		return Callback{}, fmt.Errorf("wechatpay: decode resource: %w", err)
	}
	state := strings.ToUpper(strings.TrimSpace(resource.TradeState))
	currency := strings.ToUpper(resource.Amount.Currency)
	if currency == "" {
		currency = p.currency
	}
	return Callback{
		ProviderPaymentID: resource.OutTradeNo,
		Status:            state,
		Paid:              state == "SUCCESS",
		Amount:            formatMinor(currency, resource.Amount.Total),
		Currency:          currency,
	}, nil
}

// decryptResource opens the AES-256-GCM resource carried by an APIv3 webhook.
func (p *WeChatPay) decryptResource(nonce, ciphertext, associatedData string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(ciphertext)
	if err != nil {
		return nil, fmt.Errorf("wechatpay: decode ciphertext: %w", err)
	}
	block, err := aes.NewCipher(p.apiV3Key)
	if err != nil {
		return nil, fmt.Errorf("wechatpay: cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("wechatpay: gcm: %w", err)
	}
	plaintext, err := gcm.Open(nil, []byte(nonce), raw, []byte(associatedData))
	if err != nil {
		return nil, fmt.Errorf("wechatpay: decrypt resource: %w", err)
	}
	return plaintext, nil
}
