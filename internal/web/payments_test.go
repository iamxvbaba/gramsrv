package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"telesrv/internal/domain"
)

type fakePaymentHandler struct {
	intent      domain.PaymentIntent
	found       bool
	webhookErr  error
	gotProvider string
}

func (f *fakePaymentHandler) PaymentIntentByToken(_ context.Context, token string) (domain.PaymentIntent, bool, error) {
	if f.found && token == f.intent.Token {
		return f.intent, true, nil
	}
	return domain.PaymentIntent{}, false, nil
}

func (f *fakePaymentHandler) ConfirmWebhook(_ context.Context, providerID string, _ http.Header, _ []byte) error {
	f.gotProvider = providerID
	return f.webhookErr
}

func (f *fakePaymentHandler) ProviderIDs() []string { return []string{"cryptobot"} }

func newPaymentTestHandler(t *testing.T, payments PaymentProviderHandler) http.Handler {
	t.Helper()
	h, err := NewHandler(Config{StickerSets: fakeResolver{}, PublicBaseURL: "https://links.example.test", Payments: payments})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	return h
}

func TestPaymentCheckoutRendersAndStatusReports(t *testing.T) {
	handler := &fakePaymentHandler{
		found: true,
		intent: domain.PaymentIntent{
			Token: "tok-123", FormID: 9, Status: domain.PaymentIntentPending,
			PayURL: "https://pay.example/inv", DisplayCurrency: "USD", DisplayAmount: 99,
		},
	}
	h := newPaymentTestHandler(t, handler)

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/payments/checkout?token=tok-123", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("checkout status = %d", rr.Code)
	}
	body := rr.Body.String()
	if !strings.Contains(body, "Complete payment") || !strings.Contains(body, "tok-123") {
		t.Fatalf("unexpected checkout body: %s", body)
	}

	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/payments/status?token=tok-123", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("status code = %d", rr.Code)
	}
	var payload map[string]string
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if payload["status"] != string(domain.PaymentIntentPending) || payload["pay_url"] != "https://pay.example/inv" {
		t.Fatalf("unexpected status payload: %v", payload)
	}

	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/payments/checkout?token=missing", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("missing token status = %d", rr.Code)
	}
}

func TestPaymentCheckoutRendersQRPayload(t *testing.T) {
	handler := &fakePaymentHandler{
		found: true,
		intent: domain.PaymentIntent{
			Token: "tok-qr", FormID: 9, Status: domain.PaymentIntentPending,
			QRPayload: "weixin://wxpay/bizpayurl?pr=abc", DisplayCurrency: "CNY", DisplayAmount: 1234,
		},
	}
	h := newPaymentTestHandler(t, handler)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/payments/checkout?token=tok-qr", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("checkout status = %d", rr.Code)
	}
	body := rr.Body.String()
	if !strings.Contains(body, "data:image/png;base64,") || !strings.Contains(body, "Scan this QR code") {
		t.Fatalf("checkout did not render a QR code: %s", body)
	}
	if strings.Contains(body, `id="pay"`) {
		t.Fatalf("QR-only checkout should not render a pay link: %s", body)
	}
}

const checkoutTestNanoAccount = "nano_3t6k35gi95xu6tergt6p69ck76ogmitsa8mnijtpxm9fkcm736xtoncuohr3"

// The Nano provider binds a payment to its exact raw amount, which only the
// nano: payment string carries. The checkout usually opens inside Telegram on
// the payer's phone, where the QR code on the same screen cannot be scanned, so
// the page must also offer that string as a link a wallet on the device opens.
func TestPaymentCheckoutLinksNanoPaymentString(t *testing.T) {
	const payload = "nano:" + checkoutTestNanoAccount + "?amount=4123000000000000001234567891"
	handler := &fakePaymentHandler{
		found: true,
		intent: domain.PaymentIntent{
			Token: "tok-xno", FormID: 9, Status: domain.PaymentIntentPending,
			QRPayload: payload, DisplayCurrency: "USD", DisplayAmount: 500,
		},
	}
	h := newPaymentTestHandler(t, handler)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/payments/checkout?token=tok-xno", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("checkout status = %d", rr.Code)
	}
	body := rr.Body.String()
	if !strings.Contains(body, "data:image/png;base64,") {
		t.Fatalf("checkout did not render the QR code: %s", body)
	}
	if !strings.Contains(body, `id="wallet" href="`+payload+`"`) {
		t.Fatalf("checkout did not link the nano: payment string: %s", body)
	}
	if strings.Contains(body, `id="pay"`) {
		t.Fatalf("a wallet link is not the gateway pay link: %s", body)
	}
}

// Only the exact payment string the Nano provider builds becomes a link; any
// other payload, or a nano: string of another shape, stays QR-only.
func TestCheckoutWalletURLOnlyLinksTheNanoPaymentString(t *testing.T) {
	const account = checkoutTestNanoAccount
	for _, tc := range []struct {
		payload string
		link    bool
	}{
		{"nano:" + account + "?amount=1000000000000000000000000", true},
		{"  nano:" + account + "?amount=1  ", true},
		{"weixin://wxpay/bizpayurl?pr=abc", false},
		{"https://qr.alipay.com/abc", false},
		{"javascript:alert(1)", false},
		{"nano:" + account, false},
		{"nano:" + account + "?amount=0", false},
		{"nano:" + account + "?amount=01", false},
		{"nano:" + account + "?amount=1&label=x", false},
		{"nano:" + account + "?amount=" + strings.Repeat("9", 40), false},
		{"nano:xrb_" + account[5:] + "?amount=1", false},
		{"nano:nano_4" + account[6:] + "?amount=1", false},
		{"nano:" + account + "\"onclick=x?amount=1", false},
		{"", false},
	} {
		got := checkoutWalletURL(tc.payload)
		if (got != "") != tc.link {
			t.Fatalf("checkoutWalletURL(%q) = %q, want link=%v", tc.payload, got, tc.link)
		}
	}
}

func TestPaymentWebhookAcceptsAndRejects(t *testing.T) {
	handler := &fakePaymentHandler{}
	h := newPaymentTestHandler(t, handler)

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/payments/webhook/cryptobot", strings.NewReader(`{"update":"paid"}`)))
	if rr.Code != http.StatusOK || handler.gotProvider != "cryptobot" {
		t.Fatalf("webhook status = %d provider=%q", rr.Code, handler.gotProvider)
	}

	handler.webhookErr = errors.New("bad signature")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/payments/webhook/cryptobot", strings.NewReader(`{}`)))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("rejected webhook status = %d", rr.Code)
	}

	// A rate-limited webhook asks the gateway to retry; an unknown provider is
	// a 404 so a misconfigured endpoint is not mistaken for a bad signature.
	handler.webhookErr = domain.ErrPaymentRateLimited
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/payments/webhook/cryptobot", strings.NewReader(`{}`)))
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("rate-limited webhook status = %d, want 429", rr.Code)
	}
	handler.webhookErr = domain.ErrPaymentUnknownProvider
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/payments/webhook/cryptobot", strings.NewReader(`{}`)))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("unknown-provider webhook status = %d, want 404", rr.Code)
	}

	// A gateway/node that could not be read is retryable, not a bad request.
	handler.webhookErr = domain.ErrPaymentUnavailable
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/payments/webhook/cryptobot", strings.NewReader(`{}`)))
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("unavailable webhook status = %d, want 503", rr.Code)
	}
}
