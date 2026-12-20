package paymentproviders

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestYooKassaCallbackAndCheck(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"yk-1","status":"succeeded","paid":true}`))
	}))
	defer server.Close()
	provider := &YooKassa{shopID: "s", secretKey: "k", baseURL: server.URL, client: newHTTPClient()}

	body := []byte(`{"event":"payment.succeeded","object":{"id":"yk-1","status":"succeeded","paid":true}}`)
	cb, err := provider.VerifyCallback(nil, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "yk-1" {
		t.Fatalf("verify: cb=%+v err=%v", cb, err)
	}
	checked, err := provider.Check(context.Background(), "yk-1")
	if err != nil || !checked.Paid {
		t.Fatalf("check: cb=%+v err=%v", checked, err)
	}
}

func TestTributeCallback(t *testing.T) {
	provider := &Tribute{donateLink: "https://tribute.example/pay", apiKey: "api-key"}
	body := []byte(`{"name":"new_donation","payload":{"payment_id":"tr-1","amount":5000}}`)
	header := http.Header{"Trbt-Signature": []string{hmacSHA256Hex([]byte("api-key"), body)}}
	cb, err := provider.VerifyCallback(header, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "tr-1" {
		t.Fatalf("verify: cb=%+v err=%v", cb, err)
	}
	if _, err := provider.VerifyCallback(http.Header{"Trbt-Signature": []string{"bad"}}, body); err == nil {
		t.Fatal("expected invalid signature")
	}
}

func TestPal24Callback(t *testing.T) {
	provider := &Pal24{apiToken: "token", shopID: "shop"}
	sign := md5HexUpper("1500:ord-1:token")
	body := []byte("OutSum=1500&InvId=ord-1&Status=PAID&SignatureValue=" + sign)
	cb, err := provider.VerifyCallback(nil, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "ord-1" {
		t.Fatalf("verify: cb=%+v err=%v", cb, err)
	}
}

func TestWATACallback(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	provider := &WATA{publicKey: &key.PublicKey}
	body := []byte(`{"paymentLinkId":"w-1","transactionStatus":"Paid","amount":"1500.00","currency":"RUB"}`)
	digest := sha512.Sum512(body)
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA512, digest[:])
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	header := http.Header{"X-Signature": []string{base64.StdEncoding.EncodeToString(sig)}}
	cb, err := provider.VerifyCallback(header, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "w-1" || cb.Amount != "1500.00" || cb.Currency != "RUB" {
		t.Fatalf("verify: cb=%+v err=%v", cb, err)
	}
}

func TestCloudPaymentsCallback(t *testing.T) {
	provider := &CloudPayments{apiSecret: "secret"}
	body := []byte("Status=Completed&InvoiceId=cp-1&AuthCode=123456")
	sig := hmacSHA256B64([]byte("secret"), body)
	cb, err := provider.VerifyCallback(http.Header{"X-Content-Hmac": []string{sig}}, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "cp-1" {
		t.Fatalf("verify: cb=%+v err=%v", cb, err)
	}
	// A callback with no signature header must be rejected, never skipped.
	if _, err := provider.VerifyCallback(http.Header{}, body); err == nil {
		t.Fatal("missing CloudPayments signature was accepted")
	}
	// An Authorized (two-stage) callback is authenticated but is not captured
	// yet and must not settle on its own.
	authorizedBody := []byte("Status=Authorized&InvoiceId=cp-1&AuthCode=123456")
	authorizedSig := hmacSHA256B64([]byte("secret"), authorizedBody)
	if cb, err := provider.VerifyCallback(http.Header{"X-Content-Hmac": []string{authorizedSig}}, authorizedBody); err != nil || cb.Paid {
		t.Fatalf("Authorized callback = %+v err=%v, want Paid=false", cb, err)
	}
}

func TestCloudPaymentsCheckUsesPaymentsFind(t *testing.T) {
	type responseCase struct {
		status int
		body   string
	}
	next := responseCase{status: http.StatusOK, body: `{"Success":true,"Model":{"InvoiceId":"cp-1","Status":"Completed","Amount":100.50,"Currency":"rub"}}`}
	var gotPath, gotUser, gotPass, gotBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotUser, gotPass, _ = r.BasicAuth()
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.WriteHeader(next.status)
		_, _ = w.Write([]byte(next.body))
	}))
	defer server.Close()

	provider := &CloudPayments{publicID: "pub", apiSecret: "sec", baseURL: server.URL, client: server.Client()}
	check := func() (Callback, error) {
		return provider.Check(context.Background(), "cp-1")
	}

	cb, err := check()
	if err != nil || !cb.Paid || cb.Status != "Completed" || cb.Amount != "100.50" || cb.Currency != "RUB" {
		t.Fatalf("Completed check = %+v err=%v", cb, err)
	}
	if gotPath != "/payments/find" || gotUser != "pub" || gotPass != "sec" || gotBody != `{"InvoiceId":"cp-1"}` {
		t.Fatalf("request path=%q user=%q pass=%q body=%q", gotPath, gotUser, gotPass, gotBody)
	}

	// Authorized (DMS) is not captured yet and must not settle.
	next = responseCase{status: http.StatusOK, body: `{"Success":true,"Model":{"InvoiceId":"cp-1","Status":"Authorized","Amount":100.50,"Currency":"RUB"}}`}
	if cb, err := check(); err != nil || cb.Paid || cb.Status != "Authorized" {
		t.Fatalf("Authorized check = %+v err=%v, want Paid=false", cb, err)
	}

	// Declined is a valid response with Paid=false.
	next = responseCase{status: http.StatusOK, body: `{"Success":true,"Model":{"InvoiceId":"cp-1","Status":"Declined","Amount":100.50,"Currency":"RUB"}}`}
	if cb, err := check(); err != nil || cb.Paid {
		t.Fatalf("Declined check = %+v err=%v, want Paid=false", cb, err)
	}

	// The documented not-found response is not retryable; it settles nothing.
	next = responseCase{status: http.StatusOK, body: `{"Success":false,"Message":"Not found"}`}
	if cb, err := check(); err != nil || cb.Paid {
		t.Fatalf("not-found check = %+v err=%v, want Paid=false no error", cb, err)
	}

	// An invoice mismatch cannot be used to settle a different intent.
	next = responseCase{status: http.StatusOK, body: `{"Success":true,"Model":{"InvoiceId":"other","Status":"Completed","Amount":100.50,"Currency":"RUB"}}`}
	if _, err := check(); err == nil {
		t.Fatal("invoice mismatch was accepted")
	}

	// An API-level failure remains an error so the webhook is retried.
	next = responseCase{status: http.StatusOK, body: `{"Success":false,"Message":"Internal error"}`}
	if _, err := check(); err == nil {
		t.Fatal("Success=false API error was accepted")
	}
}

func TestKassaAICallback(t *testing.T) {
	provider := &KassaAI{shopID: "7", secret2: "s2"}
	body := []byte("MERCHANT_ORDER_ID=k-1&AMOUNT=1500&SIGN=" + md5Hex("7:1500:s2:k-1"))
	cb, err := provider.VerifyCallback(nil, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "k-1" {
		t.Fatalf("verify: cb=%+v err=%v", cb, err)
	}
}

func TestRioPayCallback(t *testing.T) {
	provider := &RioPay{apiToken: "tok", webhookSecret: "wh"}
	body := []byte(`{"id":"rp-1","status":"COMPLETED"}`)
	header := http.Header{"X-Signature": []string{hmacSHA512Hex([]byte("wh"), body)}}
	cb, err := provider.VerifyCallback(header, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "rp-1" {
		t.Fatalf("verify: cb=%+v err=%v", cb, err)
	}
}

func TestRollyPayCallback(t *testing.T) {
	provider := &RollyPay{secretKey: "sec"}
	body := []byte(`{"payment_id":"ro-1","status":"paid"}`)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	header := http.Header{
		"X-Timestamp": []string{ts},
		"X-Signature": []string{hmacSHA256Hex([]byte("sec"), []byte(ts+"."+string(body)))},
	}
	cb, err := provider.VerifyCallback(header, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "ro-1" {
		t.Fatalf("verify: cb=%+v err=%v", cb, err)
	}
}

func TestAuraPayCallback(t *testing.T) {
	provider := &AuraPay{secretKey: "sec"}
	body := []byte(`{"id":"au-1","status":"PAID","amount":"100.00"}`)
	var parsed map[string]any
	_ = json.Unmarshal(body, &parsed)
	header := http.Header{"X-Signature": []string{sortedValuesHMAC("sec", parsed)}}
	cb, err := provider.VerifyCallback(header, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "au-1" {
		t.Fatalf("verify: cb=%+v err=%v", cb, err)
	}
}

func TestEtoplatezhiCallback(t *testing.T) {
	provider := &Etoplatezhi{secretKey: "sec"}
	payload := map[string]any{
		"project_id": "p",
		"payment":    map[string]any{"id": "et-1", "status": "success", "sum": map[string]any{"amount": 150000, "currency": "RUB"}},
	}
	payload["signature"] = etoplatezhiSign("sec", payload)
	body, _ := json.Marshal(payload)
	cb, err := provider.VerifyCallback(nil, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "et-1" {
		t.Fatalf("verify: cb=%+v err=%v", cb, err)
	}
}

func TestAntilopayCallback(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	provider := &Antilopay{pub: &key.PublicKey}
	body := []byte(`{"type":"payment","order_id":"alp-1","status":"SUCCESS"}`)
	sig, err := rsaSignSHA256(key, body)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	cb, err := provider.VerifyCallback(http.Header{"X-Apay-Callback": []string{sig}}, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "alp-1" {
		t.Fatalf("verify: cb=%+v err=%v", cb, err)
	}
}

func TestJupiterCallback(t *testing.T) {
	provider := &Jupiter{secret: "sec"}
	body := map[string]any{
		"token": "t", "transaction_id": "jup-1", "order_id": "ord",
		"amount": map[string]any{"value": "100.00", "currency": "RUB"},
		"status": map[string]any{"type": "success"},
	}
	body["signature"] = kvSignature("sec", []kvPart{
		{"token", "t"}, {"transaction_id", "jup-1"}, {"order_id", "ord"},
		{"amount.value", "100.00"}, {"amount.currency", "RUB"}, {"recalculated", ""}, {"status.type", "success"},
	})
	raw, _ := json.Marshal(body)
	cb, err := provider.VerifyCallback(nil, raw)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "jup-1" {
		t.Fatalf("verify: cb=%+v err=%v", cb, err)
	}
}

func TestCisPayCallback(t *testing.T) {
	provider := &CisPay{apiKey: "key"}
	body := []byte(`{"id":"cs-1","status":"PAID"}`)
	header := http.Header{"X-Signature": []string{hmacSHA256Hex([]byte("key"), body)}}
	cb, err := provider.VerifyCallback(header, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "cs-1" {
		t.Fatalf("verify: cb=%+v err=%v", cb, err)
	}
}

func TestTabPayCallback(t *testing.T) {
	provider := &TabPay{webhookSecret: "sec"}
	body := []byte(`{"id":"tp-1","status":"SUCCESS"}`)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	header := http.Header{
		"X-Timestamp":    []string{ts},
		"X-Signature-V2": []string{hmacSHA256Hex([]byte("sec"), append([]byte(ts+"."), body...))},
	}
	cb, err := provider.VerifyCallback(header, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "tp-1" {
		t.Fatalf("verify: cb=%+v err=%v", cb, err)
	}
}

func TestAnoreCallback(t *testing.T) {
	provider := &Anore{secretKey: "sec"}
	body := []byte(`{"event":"payment.succeeded","id":"an-1"}`)
	header := http.Header{"Anore-Signature": []string{hmacSHA256Hex([]byte("sec"), body)}}
	cb, err := provider.VerifyCallback(header, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "an-1" {
		t.Fatalf("verify: cb=%+v err=%v", cb, err)
	}
}

func TestPayHotCallback(t *testing.T) {
	provider := &PayHot{webhookSecret: "sec"}
	body := []byte(`{"data":{"id":"ph-1","status":"succeeded"}}`)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	sig := hmacSHA256Hex([]byte("sec"), append([]byte(ts+"."), body...))
	header := http.Header{"Payhot-Signature": []string{"t=" + ts + ",v2=" + sig}}
	cb, err := provider.VerifyCallback(header, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "ph-1" {
		t.Fatalf("verify: cb=%+v err=%v", cb, err)
	}
}

func TestDonutCallback(t *testing.T) {
	provider := &Donut{secret: "sec"}
	body := map[string]any{
		"token": "t", "transaction_id": "dnt-1", "order_id": "ord",
		"amount": map[string]any{"value": "100.00", "currency": "RUB"},
		"status": map[string]any{"type": "success"},
	}
	body["signature"] = kvSignature("sec", []kvPart{
		{"token", "t"}, {"transaction_id", "dnt-1"}, {"order_id", "ord"},
		{"amount.value", "100.00"}, {"amount.currency", "RUB"}, {"recalculated", ""}, {"status.type", "success"},
	})
	raw, _ := json.Marshal(body)
	cb, err := provider.VerifyCallback(nil, raw)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "dnt-1" {
		t.Fatalf("verify: cb=%+v err=%v", cb, err)
	}
}

func TestLavaCallback(t *testing.T) {
	provider := &Lava{webhookSecret: "sec"}
	body := []byte(`{"invoice_id":"lv-1","status":"success"}`)
	header := http.Header{"Authorization": []string{hmacSHA256Hex([]byte("sec"), body)}}
	cb, err := provider.VerifyCallback(header, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "lv-1" {
		t.Fatalf("verify: cb=%+v err=%v", cb, err)
	}
}

func TestCasheraCallback(t *testing.T) {
	provider := &Cashera{apiKey: "key", apiSecret: "secret"}
	body := []byte(`{"event":"transaction.status_updated","transaction":{"uuid":"ca-1","status":"paid"}}`)
	header := http.Header{"X-Api-Key": []string{"key"}, "X-Secret": []string{"secret"}}
	cb, err := provider.VerifyCallback(header, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "ca-1" {
		t.Fatalf("verify: cb=%+v err=%v", cb, err)
	}
	if _, err := provider.VerifyCallback(http.Header{"X-Api-Key": []string{"key"}, "X-Secret": []string{"wrong"}}, body); err == nil {
		t.Fatal("expected credential rejection")
	}
}

func TestOverpayCallbackAndCheck(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"op-1","status":"charged","amount":"1500.00","currency":"rub"}`))
	}))
	defer server.Close()
	provider := &Overpay{username: "u", password: "p", baseURL: server.URL, client: newHTTPClient()}
	cb, err := provider.VerifyCallback(nil, []byte(`{"id":"op-1","status":"charged"}`))
	if err != nil || !cb.Paid {
		t.Fatalf("verify: cb=%+v err=%v", cb, err)
	}
	checked, err := provider.Check(context.Background(), "op-1")
	if err != nil || !checked.Paid || checked.ProviderPaymentID != "op-1" ||
		checked.Amount != "1500.00" || checked.Currency != "RUB" {
		t.Fatalf("check: cb=%+v err=%v", checked, err)
	}
}

func TestOverpayCheckMatchesOrderEntryAndIdentity(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/orders/op-1":
			_, _ = w.Write([]byte(`{"orders":[{"id":"other","status":"charged","amount":"999.00","currency":"RUB"},{"id":"op-1","status":"charged","amount":"1500.00","currency":"RUB"}]}`))
		case "/orders/mismatch":
			_, _ = w.Write([]byte(`{"id":"other","status":"charged","amount":"1500.00","currency":"RUB"}`))
		case "/orders/unlisted":
			_, _ = w.Write([]byte(`{"orders":[{"id":"other","status":"charged","amount":"1500.00","currency":"RUB"}]}`))
		}
	}))
	defer server.Close()
	provider := &Overpay{username: "u", password: "p", baseURL: server.URL, client: newHTTPClient()}
	checked, err := provider.Check(context.Background(), "op-1")
	if err != nil || !checked.Paid || checked.Amount != "1500.00" || checked.Currency != "RUB" {
		t.Fatalf("matched order check = %+v err=%v", checked, err)
	}
	if _, err := provider.Check(context.Background(), "mismatch"); err == nil {
		t.Fatal("top-level order id mismatch was accepted")
	}
	if _, err := provider.Check(context.Background(), "unlisted"); err == nil {
		t.Fatal("order list without the requested id was accepted")
	}
}

func TestMulenPayCallbackAndCheck(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":55,"status":"success"}`))
	}))
	defer server.Close()
	provider := &MulenPay{apiKey: "k", baseURL: server.URL, client: newHTTPClient()}
	cb, err := provider.VerifyCallback(nil, []byte(`{"id":55,"status":"success"}`))
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "55" {
		t.Fatalf("verify: cb=%+v err=%v", cb, err)
	}
	checked, err := provider.Check(context.Background(), "55")
	if err != nil || !checked.Paid {
		t.Fatalf("check: cb=%+v err=%v", checked, err)
	}
}
