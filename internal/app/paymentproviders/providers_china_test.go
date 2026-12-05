package paymentproviders

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func mustRSAPrivatePEM(t *testing.T, key *rsa.PrivateKey) string {
	t.Helper()
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
}

func mustRSAPublicPEM(t *testing.T, key *rsa.PublicKey) string {
	t.Helper()
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: mustMarshalPKIX(t, key)}))
}

func TestAlipayCreateAndVerifyCallback(t *testing.T) {
	appKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	alipayKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		params := make(map[string]string)
		for key, list := range r.PostForm {
			if len(list) > 0 {
				params[key] = list[0]
			}
		}
		signature := params["sign"]
		delete(params, "sign")
		sig, _ := base64.StdEncoding.DecodeString(signature)
		if !rsaVerifySHA256(&appKey.PublicKey, []byte(alipaySignContent(params)), sig) {
			t.Errorf("alipay request signature invalid")
		}
		if params["method"] != "alipay.trade.precreate" {
			t.Errorf("method = %q", params["method"])
		}
		_, _ = fmt.Fprint(w, `{"alipay_trade_precreate_response":{"code":"10000","out_trade_no":"tok","qr_code":"https://qr.alipay.com/abc"}}`)
	}))
	defer server.Close()

	p := NewAlipay(AlipayConfig{
		AppID: "app", PrivateKey: mustRSAPrivatePEM(t, appKey), AlipayPublicKey: mustRSAPublicPEM(t, &alipayKey.PublicKey),
		GatewayURL: server.URL, HTTPClient: server.Client(),
	})
	charge, err := p.Create(context.Background(), ChargeRequest{Token: "tok", OrderID: "tok", Amount: "12.34", Currency: "CNY", CallbackURL: "https://x/h"})
	if err != nil || charge.QRPayload != "https://qr.alipay.com/abc" || charge.PayURL != "" {
		t.Fatalf("Create: %+v err=%v", charge, err)
	}

	unsigned := map[string]string{
		"out_trade_no": "tok", "trade_status": "TRADE_SUCCESS", "total_amount": "12.34",
		"app_id": "app", "trade_no": "T1",
	}
	sig, err := rsaSignSHA256(alipayKey, []byte(alipaySignContent(unsigned)))
	if err != nil {
		t.Fatalf("sign notify: %v", err)
	}
	form := url.Values{}
	for key, value := range unsigned {
		form.Set(key, value)
	}
	form.Set("sign_type", "RSA2")
	form.Set("sign", sig)
	cb, err := p.VerifyCallback(http.Header{}, []byte(form.Encode()))
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "tok" || cb.Amount != "12.34" {
		t.Fatalf("VerifyCallback: %+v err=%v", cb, err)
	}
	tampered := url.Values{}
	for key, value := range form {
		tampered[key] = value
	}
	tampered.Set("total_amount", "0.01")
	if _, err := p.VerifyCallback(http.Header{}, []byte(tampered.Encode())); err == nil {
		t.Fatal("expected invalid signature")
	}
}

func TestWeChatPayCreateAndVerifyCallback(t *testing.T) {
	mchKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	platformKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	const apiV3Key = "0123456789abcdef0123456789abcdef"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v3/pay/transactions/native" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		fields := parseWeChatAuthorization(t, r.Header.Get("Authorization"))
		message := "POST\n/v3/pay/transactions/native\n" + fields["timestamp"] + "\n" + fields["nonce_str"] + "\n" + string(body) + "\n"
		sig, _ := base64.StdEncoding.DecodeString(fields["signature"])
		if !rsaVerifySHA256(&mchKey.PublicKey, []byte(message), sig) {
			t.Errorf("wechat request signature invalid")
		}
		_, _ = fmt.Fprint(w, `{"code_url":"weixin://wxpay/bizpayurl?pr=abc"}`)
	}))
	defer server.Close()

	p := NewWeChatPay(WeChatPayConfig{
		MchID: "m", AppID: "a", SerialNo: "s", PrivateKey: mustRSAPrivatePEM(t, mchKey),
		APIV3Key: apiV3Key, PlatformCert: mustRSAPublicPEM(t, &platformKey.PublicKey),
		BaseURL: server.URL, HTTPClient: server.Client(),
	})
	charge, err := p.Create(context.Background(), ChargeRequest{Token: "tok", OrderID: "tok", Amount: "12.34", Currency: "CNY", CallbackURL: "https://x/h"})
	if err != nil || charge.QRPayload != "weixin://wxpay/bizpayurl?pr=abc" || charge.PayURL != "" {
		t.Fatalf("Create: %+v err=%v", charge, err)
	}

	resource := `{"out_trade_no":"tok","trade_state":"SUCCESS","amount":{"total":1234,"currency":"CNY"}}`
	block, err := aes.NewCipher([]byte(apiV3Key))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("gcm: %v", err)
	}
	const resourceNonce = "0123456789ab"
	sealed := gcm.Seal(nil, []byte(resourceNonce), []byte(resource), []byte("transaction"))
	body := fmt.Sprintf(
		`{"event_type":"TRANSACTION.SUCCESS","resource":{"algorithm":"AEAD_AES_256_GCM","ciphertext":%q,"nonce":%q,"associated_data":"transaction"}}`,
		base64.StdEncoding.EncodeToString(sealed), resourceNonce)
	const (
		headerTimestamp = "1700000000"
		headerNonce     = "headernonce"
	)
	sig, err := rsaSignSHA256(platformKey, []byte(headerTimestamp+"\n"+headerNonce+"\n"+body+"\n"))
	if err != nil {
		t.Fatalf("sign notify: %v", err)
	}
	header := http.Header{
		"Wechatpay-Signature": {sig},
		"Wechatpay-Timestamp": {headerTimestamp},
		"Wechatpay-Nonce":     {headerNonce},
	}
	cb, err := p.VerifyCallback(header, []byte(body))
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "tok" || cb.Amount != "12.34" || cb.Currency != "CNY" {
		t.Fatalf("VerifyCallback: %+v err=%v", cb, err)
	}
	if _, err := p.VerifyCallback(header, []byte(strings.Replace(body, "SUCCESS", "FAIL", 1))); err == nil {
		t.Fatal("expected tampered notification to fail")
	}
}

// parseWeChatAuthorization extracts the key="value" fields of the WECHATPAY2
// Authorization header.
func parseWeChatAuthorization(t *testing.T, header string) map[string]string {
	t.Helper()
	fields := make(map[string]string)
	_, rest, ok := strings.Cut(header, " ")
	if !ok {
		t.Fatalf("malformed authorization %q", header)
	}
	for _, part := range strings.Split(rest, ",") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		fields[key] = strings.Trim(value, `"`)
	}
	return fields
}

func TestAlipayRejectsForeignAppID(t *testing.T) {
	appKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	alipayKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	p := NewAlipay(AlipayConfig{
		AppID: "app", PrivateKey: mustRSAPrivatePEM(t, appKey), AlipayPublicKey: mustRSAPublicPEM(t, &alipayKey.PublicKey),
	})
	// Validly signed, but by a different merchant app.
	unsigned := map[string]string{
		"out_trade_no": "tok", "trade_status": "TRADE_SUCCESS", "total_amount": "12.34",
		"app_id": "someone-else", "trade_no": "T1",
	}
	sig, err := rsaSignSHA256(alipayKey, []byte(alipaySignContent(unsigned)))
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	form := url.Values{}
	for key, value := range unsigned {
		form.Set(key, value)
	}
	form.Set("sign_type", "RSA2")
	form.Set("sign", sig)
	if _, err := p.VerifyCallback(http.Header{}, []byte(form.Encode())); err == nil {
		t.Fatal("expected foreign app_id to be rejected")
	}
}

func TestWeChatPayRejectsPlatformSerialMismatch(t *testing.T) {
	mchKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	platformKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	certPEM := selfSignedCertPEM(t, platformKey, big.NewInt(0x1234))
	const apiV3Key = "0123456789abcdef0123456789abcdef"
	p := NewWeChatPay(WeChatPayConfig{
		MchID: "m", AppID: "a", SerialNo: "s", PrivateKey: mustRSAPrivatePEM(t, mchKey),
		APIV3Key: apiV3Key, PlatformCert: certPEM,
	})
	body, timestamp, nonce, sig := buildWeChatNotification(t, platformKey, apiV3Key, "tok")
	header := http.Header{
		"Wechatpay-Signature": {sig},
		"Wechatpay-Timestamp": {timestamp},
		"Wechatpay-Nonce":     {nonce},
		"Wechatpay-Serial":    {"DEADBEEF"},
	}
	if _, err := p.VerifyCallback(header, body); err == nil {
		t.Fatal("expected platform certificate serial mismatch")
	}
	header.Set("Wechatpay-Serial", "1234")
	cb, err := p.VerifyCallback(header, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "tok" {
		t.Fatalf("VerifyCallback after serial match: %+v err=%v", cb, err)
	}
}

func selfSignedCertPEM(t *testing.T, key *rsa.PrivateKey, serial *big.Int) string {
	t.Helper()
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "wechat-platform"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func buildWeChatNotification(t *testing.T, platformKey *rsa.PrivateKey, apiV3Key, outTradeNo string) ([]byte, string, string, string) {
	t.Helper()
	resource := fmt.Sprintf(`{"out_trade_no":%q,"trade_state":"SUCCESS","amount":{"total":1234,"currency":"CNY"}}`, outTradeNo)
	block, err := aes.NewCipher([]byte(apiV3Key))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("gcm: %v", err)
	}
	const resourceNonce = "0123456789ab"
	sealed := gcm.Seal(nil, []byte(resourceNonce), []byte(resource), []byte("transaction"))
	body := fmt.Sprintf(
		`{"event_type":"TRANSACTION.SUCCESS","resource":{"algorithm":"AEAD_AES_256_GCM","ciphertext":%q,"nonce":%q,"associated_data":"transaction"}}`,
		base64.StdEncoding.EncodeToString(sealed), resourceNonce)
	const (
		timestamp = "1700000000"
		nonce     = "headernonce"
	)
	sig, err := rsaSignSHA256(platformKey, []byte(timestamp+"\n"+nonce+"\n"+body+"\n"))
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return []byte(body), timestamp, nonce, sig
}
