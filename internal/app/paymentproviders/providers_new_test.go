package paymentproviders

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"hash/crc32"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestGateway2328CreateSignsBodyAndVerifiesCallback(t *testing.T) {
	const (
		project = "proj-uuid"
		apiKey  = "api-key"
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/payment" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if got := r.Header.Get("project"); got != project {
			t.Errorf("project header = %q", got)
		}
		body, _ := io.ReadAll(r.Body)
		if got := r.Header.Get("sign"); got != sign2328(body, apiKey) {
			t.Errorf("sign header = %q", got)
		}
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		if payload["amount"] != "12.34" || payload["currency"] != "USD" || payload["order_id"] != "tok" {
			t.Errorf("unexpected request: %v", payload)
		}
		if payload["url_callback"] != "https://checkout.example/webhook" {
			t.Errorf("missing callback: %v", payload)
		}
		_, _ = w.Write([]byte(`{"state":0,"result":{"uuid":"uuid-1","url":"https://2328.example/pay/uuid-1","expires_at":"2026-01-11T21:00:00Z"}}`))
	}))
	defer server.Close()

	p := New2328(Gateway2328Config{ProjectUUID: project, APIKey: apiKey, BaseURL: server.URL, HTTPClient: server.Client()})
	charge, err := p.Create(context.Background(), ChargeRequest{
		Token: "tok", OrderID: "tok", Amount: "12.34", Currency: "USD",
		CallbackURL: "https://checkout.example/webhook", ReturnURL: "https://checkout.example/return",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if charge.ProviderPaymentID != "uuid-1" || charge.PayURL != "https://2328.example/pay/uuid-1" || charge.ExpiresAt == 0 {
		t.Fatalf("unexpected charge: %+v", charge)
	}

	inner := []byte(`{"uuid":"uuid-1","order_id":"tok","amount":"12.34","currency":"USD","payment_status":"paid"}`)
	sign := sign2328(inner, apiKey)
	body := []byte(strings.TrimSuffix(string(inner), "}") + `,"sign":"` + sign + `"}`)
	cb, err := p.VerifyCallback(http.Header{}, body)
	if err != nil {
		t.Fatalf("VerifyCallback: %v", err)
	}
	if !cb.Paid || cb.ProviderPaymentID != "uuid-1" || cb.Amount != "12.34" || cb.Currency != "USD" {
		t.Fatalf("unexpected callback: %+v", cb)
	}
	if _, err := p.VerifyCallback(http.Header{}, []byte(strings.Replace(string(body), `"12.34"`, `"0.01"`, 1))); err == nil {
		t.Fatal("expected tampered callback to fail verification")
	}
}

func TestPayPalCreateAndVerifyCallback(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/oauth2/token":
			_, _ = w.Write([]byte(`{"access_token":"tok","expires_in":3600}`))
		case "/v2/checkout/orders":
			if got := r.Header.Get("Authorization"); got != "Bearer tok" {
				t.Errorf("authorization = %q", got)
			}
			body, _ := io.ReadAll(r.Body)
			var payload map[string]any
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Fatalf("decode order: %v", err)
			}
			if payload["intent"] != "CAPTURE" {
				t.Errorf("intent = %v", payload["intent"])
			}
			_, _ = w.Write([]byte(`{"id":"ORDER-1","status":"CREATED","links":[{"href":"https://www.sandbox.paypal.com/checkoutnow?token=ORDER-1","rel":"payer-action","method":"GET"}]}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	p := NewPayPal(PayPalConfig{ClientID: "c", Secret: "s", WebhookID: "WEBHOOK-1", BaseURL: server.URL, HTTPClient: server.Client()})
	charge, err := p.Create(context.Background(), ChargeRequest{
		Token: "tok", Amount: "12.34", Currency: "USD",
		ReturnURL: "https://checkout.example/return", Description: "Stars",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if charge.ProviderPaymentID != "ORDER-1" || charge.PayURL == "" {
		t.Fatalf("unexpected charge: %+v", charge)
	}

	body := []byte(`{"id":"WH-1","event_type":"PAYMENT.CAPTURE.COMPLETED","resource":{"id":"CAP-1","status":"COMPLETED","amount":{"value":"12.34","currency_code":"USD"},"supplementary_data":{"related_ids":{"order_id":"ORDER-1"}}}}`)
	const (
		transmissionID   = "transmission-id"
		transmissionTime = "2026-01-11T20:00:00Z"
	)
	message := transmissionID + "|" + transmissionTime + "|WEBHOOK-1|" +
		strconv.FormatUint(uint64(crc32.ChecksumIEEE(body)), 10)
	digest := sha256.Sum256([]byte(message))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	p.fetchCert = func(context.Context, string) (*rsa.PublicKey, error) { return &key.PublicKey, nil }
	header := http.Header{
		"Paypal-Transmission-Id":   {transmissionID},
		"Paypal-Transmission-Time": {transmissionTime},
		"Paypal-Transmission-Sig":  {base64.StdEncoding.EncodeToString(sig)},
		"Paypal-Cert-Url":          {"https://api.paypal.com/v1/notifications/certs/CERT-1"},
	}
	cb, err := p.VerifyCallback(header, body)
	if err != nil {
		t.Fatalf("VerifyCallback: %v", err)
	}
	if !cb.Paid || cb.ProviderPaymentID != "ORDER-1" || cb.Amount != "12.34" || cb.Currency != "USD" {
		t.Fatalf("unexpected callback: %+v", cb)
	}
	header.Set("Paypal-Transmission-Sig", base64.StdEncoding.EncodeToString([]byte("forged")))
	if _, err := p.VerifyCallback(header, body); err == nil {
		t.Fatal("expected forged signature to fail")
	}
}

func TestPayPalCheckCapturesApprovedOrder(t *testing.T) {
	captured := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/oauth2/token":
			_, _ = w.Write([]byte(`{"access_token":"tok","expires_in":3600}`))
		case r.URL.Path == "/v2/checkout/orders/ORDER-1" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"id":"ORDER-1","status":"APPROVED"}`))
		case r.URL.Path == "/v2/checkout/orders/ORDER-1/capture" && r.Method == http.MethodPost:
			captured = true
			_, _ = w.Write([]byte(`{"id":"ORDER-1","status":"COMPLETED","purchase_units":[{"amount":{"currency_code":"USD","value":"12.34"},"payments":{"captures":[{"id":"CAP-1","status":"COMPLETED","amount":{"currency_code":"USD","value":"12.34"}}]}}]}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	p := NewPayPal(PayPalConfig{ClientID: "c", Secret: "s", WebhookID: "WEBHOOK-1", BaseURL: server.URL, HTTPClient: server.Client()})
	p.fetchCert = func(context.Context, string) (*rsa.PublicKey, error) { return &key.PublicKey, nil }

	const (
		transmissionID   = "tid"
		transmissionTime = "2026-01-11T20:00:00Z"
	)
	body := []byte(`{"id":"WH-1","event_type":"CHECKOUT.ORDER.APPROVED","resource":{"id":"ORDER-1","status":"APPROVED"}}`)
	message := transmissionID + "|" + transmissionTime + "|WEBHOOK-1|" +
		strconv.FormatUint(uint64(crc32.ChecksumIEEE(body)), 10)
	digest := sha256.Sum256([]byte(message))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	header := http.Header{
		"Paypal-Transmission-Id":   {transmissionID},
		"Paypal-Transmission-Time": {transmissionTime},
		"Paypal-Transmission-Sig":  {base64.StdEncoding.EncodeToString(sig)},
		"Paypal-Cert-Url":          {"https://api.paypal.com/v1/notifications/certs/CERT-1"},
	}
	cb, err := p.VerifyCallback(header, body)
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "ORDER-1" {
		t.Fatalf("approved callback: %+v err=%v", cb, err)
	}
	checked, err := p.Check(context.Background(), "ORDER-1")
	if err != nil || !checked.Paid || checked.Amount != "12.34" || checked.Currency != "USD" {
		t.Fatalf("Check: %+v err=%v", checked, err)
	}
	if !captured {
		t.Fatal("approved order was not captured")
	}
}

func TestPayPalRejectsUntrustedCertificate(t *testing.T) {
	p := NewPayPal(PayPalConfig{ClientID: "c", Secret: "s", WebhookID: "w"})
	if _, err := p.downloadCert(context.Background(), "https://attacker.example/v1/notifications/certs/x"); err == nil {
		t.Fatal("expected untrusted certificate host to be rejected")
	}
	if _, err := p.downloadCert(context.Background(), "http://api.paypal.com/v1/notifications/certs/x"); err == nil {
		t.Fatal("expected non-https certificate url to be rejected")
	}
	if _, err := p.downloadCert(context.Background(), "https://api.paypal.com/other/path"); err == nil {
		t.Fatal("expected unexpected certificate path to be rejected")
	}
	if _, err := p.downloadCert(context.Background(), "https://api.paypal.com/v1/notifications/certs/../x"); err == nil {
		t.Fatal("expected certificate path traversal to be rejected")
	}
	if _, err := p.downloadCert(context.Background(), "https://api.paypal.com:8443/v1/notifications/certs/x"); err == nil {
		t.Fatal("expected non-default certificate port to be rejected")
	}
}
