package paymentproviders

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestConvertMinorUnitsSupportsEUR(t *testing.T) {
	cases := []struct {
		from          string
		minor         int64
		to            string
		rub, eur, cny float64
		want          int64
		ok            bool
	}{
		{"USD", 1000, "EUR", 0, 0.9, 0, 900, true},
		{"EUR", 900, "USD", 0, 0.9, 0, 1000, true},
		{"USD", 1000, "RUB", 90, 0, 0, 90000, true},
		{"RUB", 90000, "USD", 90, 0, 0, 1000, true},
		{"RUB", 90000, "EUR", 90, 0.9, 0, 900, true},
		{"EUR", 900, "RUB", 90, 0.9, 0, 90000, true},
		{"USD", 1000, "CNY", 0, 0, 7.2, 7200, true},
		{"CNY", 7200, "USD", 0, 0, 7.2, 1000, true},
		{"USD", 1000, "EUR", 0, 0, 0, 0, false},
		{"GBP", 1000, "USD", 90, 0.9, 7.2, 0, false},
	}
	for _, tc := range cases {
		got, ok := convertMinorUnits(tc.from, tc.minor, tc.to, tc.rub, tc.eur, tc.cny)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Errorf("convertMinorUnits(%s %d -> %s, rub=%v eur=%v cny=%v) = %d,%v want %d,%v",
				tc.from, tc.minor, tc.to, tc.rub, tc.eur, tc.cny, got, ok, tc.want, tc.ok)
		}
	}
}

func TestMollieCreateAndCheck(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v2/payments":
			_, _ = w.Write([]byte(`{"id":"tr_1","_links":{"checkout":{"href":"https://mollie.example/checkout"}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v2/payments/tr_1":
			_, _ = w.Write([]byte(`{"id":"tr_1","status":"paid","amount":{"value":"12.34","currency":"EUR"}}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	p := NewMollie(MollieConfig{APIKey: "k", BaseURL: server.URL, HTTPClient: server.Client()})
	charge, err := p.Create(context.Background(), ChargeRequest{Token: "tok", Amount: "12.34", Currency: "EUR", ReturnURL: "https://x/r", CallbackURL: "https://x/h"})
	if err != nil || charge.ProviderPaymentID != "tr_1" || charge.PayURL == "" {
		t.Fatalf("Create: %+v err=%v", charge, err)
	}
	cb, err := p.VerifyCallback(http.Header{}, []byte("id=tr_1"))
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "tr_1" {
		t.Fatalf("VerifyCallback: %+v err=%v", cb, err)
	}
	checked, err := p.Check(context.Background(), "tr_1")
	if err != nil || !checked.Paid || checked.Amount != "12.34" || checked.Currency != "EUR" {
		t.Fatalf("Check: %+v err=%v", checked, err)
	}
}

func TestAdyenCreateAndVerifyCallback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/paymentLinks" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"id":"PL1","url":"https://adyen.example/pay/PL1"}`))
	}))
	defer server.Close()

	p := NewAdyen(AdyenConfig{APIKey: "k", MerchantAccount: "M", HMACKey: hex.EncodeToString([]byte("key")), BaseURL: server.URL, HTTPClient: server.Client()})
	charge, err := p.Create(context.Background(), ChargeRequest{Token: "ref-1", Amount: "12.34", Currency: "EUR", ReturnURL: "https://x/r"})
	if err != nil || charge.ProviderPaymentID != "ref-1" || charge.PayURL == "" {
		t.Fatalf("Create: %+v err=%v", charge, err)
	}

	payload := "PSP::M:ref-1:1234:EUR:CAPTURE:true"
	mac := hmac.New(sha256.New, []byte("key"))
	mac.Write([]byte(payload))
	sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	body := []byte(fmt.Sprintf(`{"notificationItems":[{"NotificationRequestItem":{"pspReference":"PSP","originalReference":"","merchantAccountCode":"M","merchantReference":"ref-1","eventCode":"CAPTURE","success":"true","amount":{"value":1234,"currency":"EUR"},"additionalData":{"hmacSignature":%q}}}]}`, sig))
	cb, err := p.VerifyCallback(http.Header{}, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "ref-1" || cb.Amount != "12.34" {
		t.Fatalf("VerifyCallback: %+v err=%v", cb, err)
	}
	authPayload := "PSP::M:ref-1:1234:EUR:AUTHORISATION:true"
	authMac := hmac.New(sha256.New, []byte("key"))
	authMac.Write([]byte(authPayload))
	authBody := []byte(fmt.Sprintf(`{"notificationItems":[{"NotificationRequestItem":{"pspReference":"PSP","originalReference":"","merchantAccountCode":"M","merchantReference":"ref-1","eventCode":"AUTHORISATION","success":"true","amount":{"value":1234,"currency":"EUR"},"additionalData":{"hmacSignature":%q}}}]}`, base64.StdEncoding.EncodeToString(authMac.Sum(nil))))
	if authCallback, err := p.VerifyCallback(http.Header{}, authBody); err != nil || authCallback.Paid {
		t.Fatalf("AUTHORISATION must not settle: %+v err=%v", authCallback, err)
	}
	bad := []byte(fmt.Sprintf(`{"notificationItems":[{"NotificationRequestItem":{"pspReference":"PSP","merchantAccountCode":"M","merchantReference":"ref-1","eventCode":"AUTHORISATION","success":"true","amount":{"value":1234,"currency":"EUR"},"additionalData":{"hmacSignature":%q}}}]}`, "AAAA"))
	if _, err := p.VerifyCallback(http.Header{}, bad); err == nil {
		t.Fatal("expected invalid signature error")
	}
}

func TestCheckoutComCreateAndVerifyCallback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/payment-links" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"id":"pl_1","reference":"ref-1","_links":{"redirect":{"href":"https://cko.example/pay"}}}`))
	}))
	defer server.Close()

	p := NewCheckoutCom(CheckoutComConfig{SecretKey: "sk", SignatureKey: "sigkey", BaseURL: server.URL, HTTPClient: server.Client()})
	charge, err := p.Create(context.Background(), ChargeRequest{Token: "ref-1", Amount: "12.34", Currency: "EUR", ReturnURL: "https://x/r"})
	if err != nil || charge.ProviderPaymentID != "ref-1" || charge.PayURL == "" {
		t.Fatalf("Create: %+v err=%v", charge, err)
	}
	body := []byte(`{"type":"payment_captured","data":{"id":"pay_1","reference":"ref-1","status":"Captured","amount":1234,"currency":"EUR"}}`)
	mac := hmac.New(sha256.New, []byte("sigkey"))
	mac.Write(body)
	header := http.Header{"Cko-Signature": {hex.EncodeToString(mac.Sum(nil))}}
	cb, err := p.VerifyCallback(header, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "ref-1" || cb.Amount != "12.34" {
		t.Fatalf("VerifyCallback: %+v err=%v", cb, err)
	}
	approved := []byte(`{"type":"payment_approved","data":{"id":"pay_1","reference":"ref-1","status":"Authorized","amount":1234,"currency":"EUR"}}`)
	approvedMac := hmac.New(sha256.New, []byte("sigkey"))
	approvedMac.Write(approved)
	if approvedCallback, err := p.VerifyCallback(http.Header{"Cko-Signature": {hex.EncodeToString(approvedMac.Sum(nil))}}, approved); err != nil || approvedCallback.Paid {
		t.Fatalf("payment_approved must not settle: %+v err=%v", approvedCallback, err)
	}
	if _, err := p.VerifyCallback(http.Header{"Cko-Signature": {"deadbeef"}}, body); err == nil {
		t.Fatal("expected invalid signature error")
	}
}

func TestSquareCreateAndVerifyCallback(t *testing.T) {
	const webhookURL = "https://example.com/payments/webhook/square"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/online-checkout/payment-links" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"payment_link":{"id":"PL1","url":"https://square.example/pay","order_id":"ORD1"}}`))
	}))
	defer server.Close()

	p := NewSquare(SquareConfig{AccessToken: "t", LocationID: "L", SignatureKey: "sigkey", WebhookURL: webhookURL, BaseURL: server.URL, HTTPClient: server.Client()})
	charge, err := p.Create(context.Background(), ChargeRequest{Token: "tok", Amount: "12.34", Currency: "USD", ReturnURL: "https://x/r"})
	if err != nil || charge.ProviderPaymentID != "ORD1" || charge.PayURL == "" {
		t.Fatalf("Create: %+v err=%v", charge, err)
	}
	body := []byte(`{"type":"payment.updated","data":{"object":{"payment":{"id":"pay1","order_id":"ORD1","status":"COMPLETED","amount_money":{"amount":1234,"currency":"USD"}}}}}`)
	mac := hmac.New(sha256.New, []byte("sigkey"))
	mac.Write([]byte(webhookURL))
	mac.Write(body)
	header := http.Header{"X-Square-Hmacsha256-Signature": {base64.StdEncoding.EncodeToString(mac.Sum(nil))}}
	cb, err := p.VerifyCallback(header, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "ORD1" || cb.Amount != "12.34" {
		t.Fatalf("VerifyCallback: %+v err=%v", cb, err)
	}
	if _, err := p.VerifyCallback(http.Header{"X-Square-Hmacsha256-Signature": {"nope"}}, body); err == nil {
		t.Fatal("expected invalid signature error")
	}
}

func TestCryptomusCreateAndVerifyCallback(t *testing.T) {
	const (
		merchant = "merchant-uuid"
		apiKey   = "api-key"
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/payment" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if r.Header.Get("merchant") != merchant {
			t.Errorf("merchant header = %q", r.Header.Get("merchant"))
		}
		body, _ := io.ReadAll(r.Body)
		if got := r.Header.Get("sign"); got != cryptomusSign(string(body), apiKey) {
			t.Errorf("sign = %q", got)
		}
		_, _ = w.Write([]byte(`{"state":0,"result":{"uuid":"u1","url":"https://cryptomus.example/pay"}}`))
	}))
	defer server.Close()

	p := NewCryptomus(CryptomusConfig{MerchantID: merchant, APIKey: apiKey, BaseURL: server.URL, HTTPClient: server.Client()})
	charge, err := p.Create(context.Background(), ChargeRequest{Token: "tok", Amount: "12.34", Currency: "USD", ReturnURL: "https://x/r", CallbackURL: "https://x/h"})
	if err != nil || charge.ProviderPaymentID != "u1" || charge.PayURL == "" {
		t.Fatalf("Create: %+v err=%v", charge, err)
	}
	inner := `{"uuid":"u1","status":"paid","amount":"12.34","currency":"USD"}`
	sign := cryptomusSign(cryptomusEscapeSlash(inner), apiKey)
	body := []byte(inner[:len(inner)-1] + `,"sign":` + jsonStringNoHTML(sign) + `}`)
	cb, err := p.VerifyCallback(http.Header{}, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "u1" {
		t.Fatalf("VerifyCallback: %+v err=%v", cb, err)
	}
}

func TestCoinGateCreateCallbackAndCheck(t *testing.T) {
	const secret = "webhook-secret"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/orders":
			if got := r.Header.Get("Authorization"); got != "Token tok" {
				t.Errorf("authorization = %q", got)
			}
			_, _ = w.Write([]byte(`{"id":123,"order_id":"o1","payment_url":"https://coingate.example/pay"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/orders/123":
			_, _ = w.Write([]byte(`{"id":123,"status":"paid","price_amount":"12.34","price_currency":"USD"}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	p := NewCoinGate(CoinGateConfig{APIToken: "tok", WebhookSecret: secret, BaseURL: server.URL, HTTPClient: server.Client()})
	charge, err := p.Create(context.Background(), ChargeRequest{Token: "tok", OrderID: "o1", Amount: "12.34", Currency: "USD", ReturnURL: "https://x/r", CallbackURL: "https://x/h"})
	if err != nil || charge.ProviderPaymentID != "123" || charge.PayURL == "" {
		t.Fatalf("Create: %+v err=%v", charge, err)
	}
	token := hmacSHA256Hex([]byte(secret), []byte("o1"))
	cb, err := p.VerifyCallback(http.Header{}, []byte("id=123&order_id=o1&status=paid&token="+token))
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "123" {
		t.Fatalf("VerifyCallback: %+v err=%v", cb, err)
	}
	if _, err := p.VerifyCallback(http.Header{}, []byte("id=123&order_id=o1&token=wrong")); err == nil {
		t.Fatal("expected invalid token error")
	}
	checked, err := p.Check(context.Background(), "123")
	if err != nil || !checked.Paid || checked.Amount != "12.34" {
		t.Fatalf("Check: %+v err=%v", checked, err)
	}
}

func TestNowPaymentsCreateAndVerifyCallback(t *testing.T) {
	const ipn = "ipn-secret"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/invoice" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if got := r.Header.Get("x-api-key"); got != "k" {
			t.Errorf("x-api-key = %q", got)
		}
		_, _ = w.Write([]byte(`{"id":555,"invoice_url":"https://nowpayments.example/pay"}`))
	}))
	defer server.Close()

	p := NewNowPayments(NowPaymentsConfig{APIKey: "k", IPNSecret: ipn, BaseURL: server.URL, HTTPClient: server.Client()})
	charge, err := p.Create(context.Background(), ChargeRequest{Token: "tok", OrderID: "o1", Amount: "12.34", Currency: "USD", ReturnURL: "https://x/r", CallbackURL: "https://x/h"})
	if err != nil || charge.ProviderPaymentID != "555" || charge.PayURL == "" {
		t.Fatalf("Create: %+v err=%v", charge, err)
	}
	payload := map[string]any{"payment_status": "finished", "invoice_id": 555, "price_amount": 12.34, "price_currency": "USD"}
	sorted, err := marshalCompact(payload)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	sig := hmacSHA512Hex([]byte(ipn), []byte(sorted))
	cb, err := p.VerifyCallback(http.Header{"X-Nowpayments-Sig": {sig}}, []byte(sorted))
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "555" || cb.Amount != "12.34" {
		t.Fatalf("VerifyCallback: %+v err=%v", cb, err)
	}
	if _, err := p.VerifyCallback(http.Header{"X-Nowpayments-Sig": {"bad"}}, []byte(sorted)); err == nil {
		t.Fatal("expected invalid signature error")
	}
}

func TestOpenNodeCreateAndVerifyCallback(t *testing.T) {
	const apiKey = "on-key"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/charges":
			_, _ = w.Write([]byte(`{"data":{"id":"ch1","hosted_checkout_url":"https://opennode.example/pay"}}`))
		case "/v1/charge/ch1":
			_, _ = w.Write([]byte(`{"data":{"id":"ch1","status":"paid","amount":"12.34","currency":"USD"}}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	p := NewOpenNode(OpenNodeConfig{APIKey: apiKey, BaseURL: server.URL, HTTPClient: server.Client()})
	charge, err := p.Create(context.Background(), ChargeRequest{Token: "tok", Amount: "12.34", Currency: "USD", ReturnURL: "https://x/r", CallbackURL: "https://x/h"})
	if err != nil || charge.ProviderPaymentID != "ch1" || charge.PayURL == "" {
		t.Fatalf("Create: %+v err=%v", charge, err)
	}
	hashed := hmacSHA256Hex([]byte(apiKey), []byte("ch1"))
	body := []byte(`{"id":"ch1","status":"paid","hashed_order":` + jsonStringNoHTML(hashed) + `}`)
	cb, err := p.VerifyCallback(http.Header{}, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "ch1" {
		t.Fatalf("VerifyCallback: %+v err=%v", cb, err)
	}
	if _, err := p.VerifyCallback(http.Header{}, []byte(`{"id":"ch1","status":"paid","hashed_order":"bad"}`)); err == nil {
		t.Fatal("expected invalid hash error")
	}
	checked, err := p.Check(context.Background(), "ch1")
	if err != nil || !checked.Paid || checked.ProviderPaymentID != "ch1" || checked.Amount != "12.34" || checked.Currency != "USD" {
		t.Fatalf("Check: %+v err=%v", checked, err)
	}
}
