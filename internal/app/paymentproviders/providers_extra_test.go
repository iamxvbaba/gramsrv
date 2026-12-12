package paymentproviders

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"testing"
)

func TestAllFactoriesBuildWithMinimalSettings(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	pubPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: mustMarshalPKIX(t, &key.PublicKey)})
	privPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})

	settings := map[string]Settings{
		"cryptobot":     {"api_token": "x"},
		"heleket":       {"merchant_id": "m", "api_key": "k"},
		"platega":       {"merchant_id": "m", "secret": "s"},
		"stripe":        {"secret_key": "sk"},
		"yookassa":      {"shop_id": "s", "secret_key": "k"},
		"tribute":       {"donate_link": "https://tribute.example/pay", "api_key": "k"},
		"mulenpay":      {"api_key": "k", "shop_id": "s", "secret_key": "x"},
		"pal24":         {"api_token": "t", "shop_id": "s"},
		"wata":          {"access_token": "t", "public_key": string(pubPEM)},
		"cloudpayments": {"public_id": "p", "api_secret": "s"},
		"freekassa":     {"shop_id": "s", "api_key": "k", "secret_word_2": "x"},
		"kassa_ai":      {"shop_id": "s", "api_key": "k", "secret_word_2": "x"},
		"riopay":        {"api_token": "t"},
		"severpay":      {"mid": "m", "token": "t"},
		"rollypay":      {"api_key": "k", "secret_key": "s"},
		"overpay":       {"username": "u", "password": "p", "project_id": "proj"},
		"aurapay":       {"api_key": "k", "shop_id": "s", "secret_key": "x"},
		"etoplatezhi":   {"project_id": "p", "secret_key": "s"},
		"antilopay":     {"project_id": "p", "secret_id": "s", "private_key": string(privPEM), "public_key": string(pubPEM)},
		"jupiter":       {"token": "t", "secret": "s"},
		"cispay":        {"shop_id": "s", "api_key": "k"},
		"tabpay":        {"api_key": "k", "webhook_secret": "s"},
		"anore":         {"api_key": "k", "secret_key": "s"},
		"payhot":        {"api_key": "k", "webhook_secret": "s"},
		"paritypay":     {"shop_id": "s", "secret_key": "k", "callback_secret": "c"},
		"donut":         {"token": "t", "secret": "s"},
		"lava":          {"shop_id": "s", "secret_key": "k", "webhook_secret": "w"},
		"cashera":       {"api_key": "k", "api_secret": "s"},
		"2328":          {"project_uuid": "p", "api_key": "k"},
		"paypal":        {"client_id": "c", "secret": "s", "webhook_id": "w"},
		"mollie":        {"api_key": "k"},
		"adyen":         {"api_key": "k", "merchant_account": "m", "hmac_key": "00"},
		"checkoutcom":   {"secret_key": "sk"},
		"square":        {"access_token": "t", "location_id": "L", "signature_key": "s", "webhook_url": "https://x/hook"},
		"cryptomus":     {"merchant_id": "m", "api_key": "k"},
		"coingate":      {"api_token": "t", "webhook_secret": "s"},
		"nowpayments":   {"api_key": "k", "ipn_secret": "s"},
		"opennode":      {"api_key": "k"},
		"nano":          {"account": nanoGenesis, "node_url": "http://127.0.0.1:7076", "price": "1"},
		"alipay":        {"app_id": "a", "private_key": string(privPEM), "alipay_public_key": string(pubPEM)},
		"wechatpay":     {"mch_id": "m", "app_id": "a", "serial_no": "s", "private_key": string(privPEM), "api_v3_key": "0123456789abcdef0123456789abcdef", "platform_cert": string(pubPEM)},
	}
	for name, cfg := range settings {
		provider, ok := Build(name, cfg)
		if !ok || provider == nil {
			t.Errorf("Build(%q) failed", name)
			continue
		}
		if provider.ID() != name {
			t.Errorf("Build(%q) returned id %q", name, provider.ID())
		}
	}
	if got := len(FactoryNames()); got != len(settings) {
		t.Errorf("FactoryNames()=%d, settings table has %d", got, len(settings))
	}
}

func TestFreekassaSignature(t *testing.T) {
	provider := &Freekassa{shopID: "42", secret2: "secret"}
	orderID := "fk_1_abc"
	amount := "1500.00"
	sign := md5Hex("42:1500:secret:" + orderID)
	body := []byte("MERCHANT_ORDER_ID=" + orderID + "&AMOUNT=" + amount + "&SIGN=" + sign)
	cb, err := provider.VerifyCallback(http.Header{}, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != orderID {
		t.Fatalf("verify: cb=%+v err=%v", cb, err)
	}
}

func TestParityPaySignature(t *testing.T) {
	provider := &ParityPay{callbackSecret: "cb-secret"}
	body := []byte(`{"id":"inv-1","status":"PAID","amount":1500.5}`)
	// Signature covers the concatenated values of the sorted keys, preserving
	// number text.
	expected := hmacSHA256Hex([]byte("cb-secret"), []byte("1500.5inv-1PAID"))
	cb, err := provider.VerifyCallback(http.Header{"X-Signature": []string{expected}}, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "inv-1" {
		t.Fatalf("verify: cb=%+v err=%v", cb, err)
	}
}

func TestSeverPaySignature(t *testing.T) {
	provider := &SeverPay{token: "sp-token"}
	inner := map[string]any{"id": "sev-1", "status": "success"}
	sign, err := severSignPayload("sp-token", map[string]any{"type": "payin", "data": inner})
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	body := []byte(`{"type":"payin","data":{"id":"sev-1","status":"success"},"sign":"` + sign + `"}`)
	cb, err := provider.VerifyCallback(http.Header{}, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "sev-1" {
		t.Fatalf("verify: cb=%+v err=%v", cb, err)
	}
}

func mustMarshalPKIX(t *testing.T, key any) []byte {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		t.Fatalf("marshal pkix: %v", err)
	}
	return der
}
