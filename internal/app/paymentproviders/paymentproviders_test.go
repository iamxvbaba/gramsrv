package paymentproviders

import (
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

func TestCryptoBotCreateSignsRequestAndVerifiesCallback(t *testing.T) {
	const token = "test-token"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/createInvoice" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if got := r.Header.Get("Crypto-Pay-API-Token"); got != token {
			t.Errorf("token header = %q", got)
		}
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		if payload["amount"] != "12.34" || payload["asset"] != "USDT" {
			t.Errorf("unexpected request: %v", payload)
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"invoice_id":42,"bot_invoice_url":"https://t.me/pay/42"}}`))
	}))
	defer server.Close()

	p := NewCryptoBot(CryptoBotConfig{Token: token, BaseURL: server.URL})
	charge, err := p.Create(context.Background(), ChargeRequest{Token: "tok", Amount: "12.34", Currency: "USD"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if charge.ProviderPaymentID != "42" || charge.PayURL != "https://t.me/pay/42" {
		t.Fatalf("unexpected charge: %+v", charge)
	}

	body := []byte(`{"update_type":"invoice_paid","payload":{"invoice_id":42,"status":"paid","paid_at":1700000000}}`)
	key := sha256.Sum256([]byte(token))
	mac := hmac.New(sha256.New, key[:])
	mac.Write(body)
	sig := hex.EncodeToString(mac.Sum(nil))
	header := http.Header{"Crypto-Pay-Api-Signature": []string{sig}}
	cb, err := p.VerifyCallback(header, body)
	if err != nil {
		t.Fatalf("VerifyCallback: %v", err)
	}
	if !cb.Paid || cb.ProviderPaymentID != "42" {
		t.Fatalf("unexpected callback: %+v", cb)
	}
	if _, err := p.VerifyCallback(http.Header{"Crypto-Pay-Api-Signature": []string{"bad"}}, body); err == nil {
		t.Fatal("expected invalid signature error")
	}
}

func TestHeleketCreateSignsBody(t *testing.T) {
	const apiKey = "secret-key"
	const merchant = "merchant-1"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if r.Header.Get("merchant") != merchant {
			t.Errorf("merchant header = %q", r.Header.Get("merchant"))
		}
		encoded := base64.StdEncoding.EncodeToString(raw)
		sum := md5.Sum([]byte(encoded + apiKey))
		if want := hex.EncodeToString(sum[:]); r.Header.Get("sign") != want {
			t.Errorf("sign header = %q want %q", r.Header.Get("sign"), want)
		}
		_, _ = w.Write([]byte(`{"state":0,"result":{"uuid":"uuid-1","url":"https://heleket.example/pay/uuid-1"}}`))
	}))
	defer server.Close()

	p := NewHeleket(HeleketConfig{MerchantID: merchant, APIKey: apiKey, BaseURL: server.URL})
	charge, err := p.Create(context.Background(), ChargeRequest{Token: "tok", OrderID: "tok", Amount: "890.00", Currency: "RUB"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if charge.ProviderPaymentID != "uuid-1" || charge.PayURL == "" {
		t.Fatalf("unexpected charge: %+v", charge)
	}
}

func TestHeleketVerifyCallbackPreservesKeyOrder(t *testing.T) {
	const apiKey = "secret-key"
	p := NewHeleket(HeleketConfig{MerchantID: "m", APIKey: apiKey, BaseURL: "https://api.heleket.com/v1"})

	// Callback bodies arrive with keys in wire order; the signature covers that
	// exact order with the sign field removed and slashes escaped.
	bodyWithoutSign := `{"status":"paid","uuid":"uuid-9","order_id":"tok","result":"ok"}`
	escaped := strings.ReplaceAll(bodyWithoutSign, "/", `\/`)
	encoded := base64.StdEncoding.EncodeToString([]byte(escaped))
	sum := md5.Sum([]byte(encoded + apiKey))
	sign := hex.EncodeToString(sum[:])
	body := []byte(`{"status":"paid","uuid":"uuid-9","order_id":"tok","result":"ok","sign":"` + sign + `"}`)

	cb, err := p.VerifyCallback(nil, body)
	if err != nil {
		t.Fatalf("VerifyCallback: %v", err)
	}
	if !cb.Paid || cb.ProviderPaymentID != "uuid-9" {
		t.Fatalf("unexpected callback: %+v", cb)
	}

	bad := []byte(`{"status":"paid","uuid":"uuid-9","order_id":"tok","result":"ok","sign":"deadbeef"}`)
	if _, err := p.VerifyCallback(nil, bad); err == nil {
		t.Fatal("expected invalid signature error")
	}
}

func TestPlategaCreateAndCallback(t *testing.T) {
	const merchant = "m-1"
	const secret = "s-1"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-MerchantId") != merchant || r.Header.Get("X-Secret") != secret {
			t.Errorf("bad credentials")
		}
		_, _ = w.Write([]byte(`{"transactionId":"tx-1","redirect":"https://platega.example/pay/tx-1","status":"PENDING","expiresIn":"00:30:00"}`))
	}))
	defer server.Close()

	p := NewPlatega(PlategaConfig{MerchantID: merchant, Secret: secret, BaseURL: server.URL, Currency: "RUB"})
	charge, err := p.Create(context.Background(), ChargeRequest{Token: "tok", Amount: "1500.00", Currency: "RUB"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if charge.ProviderPaymentID != "tx-1" || charge.PayURL == "" {
		t.Fatalf("unexpected charge: %+v", charge)
	}
	if charge.ExpiresAt == 0 {
		t.Fatalf("expected expiry, got %+v", charge)
	}

	header := http.Header{"X-Merchantid": []string{merchant}, "X-Secret": []string{secret}}
	cb, err := p.VerifyCallback(header, []byte(`{"id":"tx-1","status":"CONFIRMED","amount":"1500.00","currency":"RUB"}`))
	if err != nil {
		t.Fatalf("VerifyCallback: %v", err)
	}
	if !cb.Paid || cb.ProviderPaymentID != "tx-1" || cb.Amount != "1500.00" || cb.Currency != "RUB" {
		t.Fatalf("unexpected callback: %+v", cb)
	}
	if _, err := p.VerifyCallback(http.Header{"X-Merchantid": []string{merchant}, "X-Secret": []string{"bad"}}, nil); err == nil {
		t.Fatal("expected credential error")
	}
}

// fakeProvider drives the service test without any network.
type fakeProvider struct {
	currency string
	last     ChargeRequest
}

func (f *fakeProvider) ID() string          { return "fake" }
func (f *fakeProvider) DisplayName() string { return "Fake" }
func (f *fakeProvider) Kind() Kind          { return KindFiat }
func (f *fakeProvider) Currency() string    { return f.currency }
func (f *fakeProvider) Create(_ context.Context, req ChargeRequest) (Charge, error) {
	f.last = req
	return Charge{ProviderPaymentID: "inv-1", PayURL: "https://pay.example/inv-1"}, nil
}
func (f *fakeProvider) VerifyCallback(_ http.Header, body []byte) (Callback, error) {
	var parsed struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Callback{}, err
	}
	return Callback{
		ProviderPaymentID: parsed.ID, Status: "paid", Paid: parsed.ID != "",
		Amount: "0.99", Currency: f.currency,
	}, nil
}

func TestServiceCheckoutAndWebhookAreIdempotent(t *testing.T) {
	store := memory.NewPaymentIntentStore()
	provider := &fakeProvider{currency: "USD"}
	now := time.Unix(1_700_000_000, 0)
	svc := NewService(Config{
		IntentStore:   store,
		Registry:      NewRegistry(nil, provider),
		PublicBaseURL: "https://gramsrv.example",
		TopupTiers:    []domain.StarsTopupTier{{Stars: 1000, Currency: "USD", Amount: 99}},
		USDToRUB:      90,
		IntentTTL:     10 * time.Minute,
		Now:           func() time.Time { return now },
	})

	res, err := svc.CreateCheckout(context.Background(), domain.PaymentCheckoutRequest{
		BuyerUserID: 7, FormID: 5, Product: domain.PaymentProductStarsTopup,
		Stars: 1000, Currency: "USD", Amount: 99,
	})
	if err != nil {
		t.Fatalf("CreateCheckout: %v", err)
	}
	if res.Token == "" || res.PayURL != "https://pay.example/inv-1" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if provider.last.Amount != "0.99" || provider.last.Currency != "USD" {
		t.Fatalf("unexpected charge request: %+v", provider.last)
	}
	if provider.last.CallbackURL != "https://gramsrv.example/payments/webhook/fake" {
		t.Fatalf("unexpected callback url: %q", provider.last.CallbackURL)
	}

	intent, found, err := svc.PaymentIntentByToken(context.Background(), res.Token)
	if err != nil || !found {
		t.Fatalf("intent lookup: found=%v err=%v", found, err)
	}
	if intent.Status != domain.PaymentIntentPending || intent.FormID != 5 || intent.BuyerUserID != 7 {
		t.Fatalf("unexpected intent: %+v", intent)
	}

	if err := svc.ConfirmWebhook(context.Background(), "fake", nil, []byte(`{"id":"inv-1"}`)); err != nil {
		t.Fatalf("ConfirmWebhook: %v", err)
	}
	intent, _, _ = svc.PaymentIntentByToken(context.Background(), res.Token)
	if !intent.Paid() {
		t.Fatalf("intent not paid: %+v", intent)
	}
	// A replayed callback must be a no-op.
	if err := svc.ConfirmWebhook(context.Background(), "fake", nil, []byte(`{"id":"inv-1"}`)); err != nil {
		t.Fatalf("replay ConfirmWebhook: %v", err)
	}
	if err := svc.ConfirmWebhook(context.Background(), "unknown", nil, nil); err == nil {
		t.Fatal("expected unknown provider error")
	}
}

func TestStripeCreateAndVerifyWebhook(t *testing.T) {
	const secret = "sk_test_123"
	const webhookSecret = "whsec_test"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/checkout/sessions" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer "+secret {
			t.Errorf("bad auth: %q", r.Header.Get("Authorization"))
		}
		_ = r.ParseForm()
		if r.Form.Get("line_items[0][price_data][unit_amount]") != "1299" {
			t.Errorf("unexpected amount: %q", r.Form.Get("line_items[0][price_data][unit_amount]"))
		}
		if r.Form.Get("metadata[token]") != "tok-1" {
			t.Errorf("unexpected token: %q", r.Form.Get("metadata[token]"))
		}
		_, _ = w.Write([]byte(`{"id":"cs_123","url":"https://checkout.stripe.com/cs_123","expires_at":1700003600}`))
	}))
	defer server.Close()

	p := NewStripe(StripeConfig{SecretKey: secret, WebhookSecret: webhookSecret, BaseURL: server.URL, Currency: "USD"})
	charge, err := p.Create(context.Background(), ChargeRequest{Token: "tok-1", Amount: "12.99", Currency: "USD", ReturnURL: "https://gramsrv.example/payments/checkout?token=tok-1"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if charge.ProviderPaymentID != "cs_123" || charge.PayURL == "" {
		t.Fatalf("unexpected charge: %+v", charge)
	}

	body := []byte(`{"type":"checkout.session.completed","data":{"object":{"id":"cs_123","payment_status":"paid","metadata":{"token":"tok-1"}}}}`)
	ts := time.Now().Unix()
	mac := hmac.New(sha256.New, []byte(webhookSecret))
	mac.Write([]byte(strconv.FormatInt(ts, 10)))
	mac.Write([]byte("."))
	mac.Write(body)
	sig := hex.EncodeToString(mac.Sum(nil))
	header := http.Header{"Stripe-Signature": []string{fmt.Sprintf("t=%d,v1=%s", ts, sig)}}
	cb, err := p.VerifyCallback(header, body)
	if err != nil {
		t.Fatalf("VerifyCallback: %v", err)
	}
	if !cb.Paid || cb.ProviderPaymentID != "cs_123" {
		t.Fatalf("unexpected callback: %+v", cb)
	}
	// A stale timestamp must be rejected.
	stale := http.Header{"Stripe-Signature": []string{fmt.Sprintf("t=%d,v1=%s", ts-1000, sig)}}
	if _, err := p.VerifyCallback(stale, body); err == nil {
		t.Fatal("expected stale-signature rejection")
	}
}

type fakeSettler struct{ settled []string }

func (f *fakeSettler) SettlePaidIntent(_ context.Context, intent domain.PaymentIntent) error {
	f.settled = append(f.settled, intent.Token)
	return nil
}

func TestServiceReconcileSettlesPaidOnce(t *testing.T) {
	st := memory.NewPaymentIntentStore()
	provider := &fakeProvider{currency: "USD"}
	settler := &fakeSettler{}
	svc := NewService(Config{
		IntentStore: st, Registry: NewRegistry(nil, provider), Settler: settler,
		PublicBaseURL: "https://gramsrv.example",
		TopupTiers:    []domain.StarsTopupTier{{Stars: 1000, Currency: "USD", Amount: 99}},
	})
	res, err := svc.CreateCheckout(context.Background(), domain.PaymentCheckoutRequest{
		BuyerUserID: 7, FormID: 5, Product: domain.PaymentProductStarsTopup,
		Stars: 1000, Currency: "USD", Amount: 99,
	})
	if err != nil {
		t.Fatalf("CreateCheckout: %v", err)
	}
	if err := svc.ConfirmWebhook(context.Background(), "fake", nil, []byte(`{"id":"inv-1"}`)); err != nil {
		t.Fatalf("ConfirmWebhook: %v", err)
	}
	n, err := svc.ReconcileOnce(context.Background())
	if err != nil || n != 1 || len(settler.settled) != 1 || settler.settled[0] != res.Token {
		t.Fatalf("first reconcile: n=%d err=%v settled=%v", n, err, settler.settled)
	}
	n, err = svc.ReconcileOnce(context.Background())
	if err != nil || n != 0 || len(settler.settled) != 1 {
		t.Fatalf("second reconcile should be a no-op: n=%d err=%v settled=%v", n, err, settler.settled)
	}
}

func TestServiceTopupOptionsConvertCurrency(t *testing.T) {
	provider := &fakeProvider{currency: "RUB"}
	svc := NewService(Config{
		Registry:   NewRegistry(nil, provider),
		TopupTiers: []domain.StarsTopupTier{{Stars: 1000, Currency: "USD", Amount: 99}},
		USDToRUB:   90,
	})
	options := svc.TopupOptions()
	if len(options) != 1 {
		t.Fatalf("expected one option, got %+v", options)
	}
	if options[0].Currency != "RUB" || options[0].Amount != 8910 {
		t.Fatalf("unexpected conversion: %+v", options[0])
	}
}
