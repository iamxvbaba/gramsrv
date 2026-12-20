package paymentproviders

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

// paymentFake is a configurable Provider for service-level tests.
type paymentFake struct {
	id, currency       string
	paid               bool
	amount, cbCurrency string
	verifyID           string
	checkID            string
	checkPaid          bool
	checkCalls         int
	checkAmount        string
	checkCurrency      string
	checkNoAmount      bool
}

func (f *paymentFake) ID() string          { return f.id }
func (f *paymentFake) DisplayName() string { return f.id }
func (f *paymentFake) Kind() Kind          { return KindFiat }
func (f *paymentFake) Currency() string    { return f.currency }
func (f *paymentFake) Create(context.Context, ChargeRequest) (Charge, error) {
	return Charge{ProviderPaymentID: "inv", PayURL: "https://pay.example/inv"}, nil
}
func (f *paymentFake) VerifyCallback(http.Header, []byte) (Callback, error) {
	id := f.verifyID
	if id == "" {
		id = "inv"
	}
	return Callback{ProviderPaymentID: id, Paid: f.paid, Amount: f.amount, Currency: f.cbCurrency}, nil
}
func (f *paymentFake) Check(context.Context, string) (Callback, error) {
	f.checkCalls++
	id := f.checkID
	if id == "" {
		id = "inv"
	}
	if f.checkNoAmount {
		return Callback{ProviderPaymentID: id, Paid: f.checkPaid}, nil
	}
	amount := f.checkAmount
	if amount == "" {
		amount = f.amount
	}
	currency := f.checkCurrency
	if currency == "" {
		currency = f.cbCurrency
	}
	return Callback{ProviderPaymentID: id, Paid: f.checkPaid, Amount: amount, Currency: currency}, nil
}

type failingSettler struct{}

func (failingSettler) SettlePaidIntent(context.Context, domain.PaymentIntent) error {
	return errors.New("settlement unavailable")
}

type noopSettler struct{}

func (noopSettler) SettlePaidIntent(context.Context, domain.PaymentIntent) error { return nil }

func newSvc(store *memory.PaymentIntentStore, provider Provider, settler Settler) *Service {
	return NewService(Config{
		IntentStore: store, Registry: NewRegistry(nil, provider), Settler: settler,
		PublicBaseURL: "https://gramsrv.example",
		TopupTiers:    []domain.StarsTopupTier{{Stars: 1000, Currency: "USD", Amount: 100}},
	})
}

func openIntent(t *testing.T, svc *Service) domain.PaymentIntent {
	t.Helper()
	res, err := svc.CreateCheckout(context.Background(), domain.PaymentCheckoutRequest{
		BuyerUserID: 7, FormID: 5, Product: domain.PaymentProductStarsTopup,
		Stars: 1000, Currency: "USD", Amount: 100,
	})
	if err != nil {
		t.Fatalf("CreateCheckout: %v", err)
	}
	intent, _, _ := svc.PaymentIntentByToken(context.Background(), res.Token)
	return intent
}

func TestConfirmWebhookRejectsUnderpayment(t *testing.T) {
	store := memory.NewPaymentIntentStore()
	provider := &paymentFake{id: "fake", currency: "USD", paid: true, amount: "0.50", cbCurrency: "USD", checkPaid: true}
	svc := newSvc(store, provider, noopSettler{})
	intent := openIntent(t, svc)

	if err := svc.ConfirmWebhook(context.Background(), "fake", nil, nil); err == nil {
		t.Fatal("expected underpayment to be rejected")
	}
	after, _, _ := svc.PaymentIntentByToken(context.Background(), intent.Token)
	if after.Paid() {
		t.Fatalf("underpaid intent must stay pending: %+v", after)
	}

	// An amount that covers the intent is accepted.
	provider.amount = "1.00"
	if err := svc.ConfirmWebhook(context.Background(), "fake", nil, nil); err != nil {
		t.Fatalf("covering amount should be accepted: %v", err)
	}
	after, _, _ = svc.PaymentIntentByToken(context.Background(), intent.Token)
	if !after.Paid() {
		t.Fatalf("intent should be paid: %+v", after)
	}
}

func TestConfirmWebhookRejectsCheckIdentityMismatch(t *testing.T) {
	store := memory.NewPaymentIntentStore()
	provider := &paymentFake{id: "fake", currency: "USD", paid: true, checkID: "other", checkPaid: true}
	svc := newSvc(store, provider, noopSettler{})
	intent := openIntent(t, svc)

	if err := svc.ConfirmWebhook(context.Background(), "fake", nil, nil); err == nil {
		t.Fatal("expected mismatched gateway payment id to be rejected")
	}
	after, _, _ := svc.PaymentIntentByToken(context.Background(), intent.Token)
	if after.Paid() {
		t.Fatalf("mismatched callback must not mark intent paid: %+v", after)
	}
}

func TestConfirmWebhookUnknownInvoiceSkipsGatewayCall(t *testing.T) {
	store := memory.NewPaymentIntentStore()
	provider := &paymentFake{id: "fake", currency: "USD", paid: true, verifyID: "unknown", checkPaid: true}
	svc := newSvc(store, provider, noopSettler{})

	if err := svc.ConfirmWebhook(context.Background(), "fake", nil, nil); err != nil {
		t.Fatalf("unknown invoice should be a no-op: %v", err)
	}
	if provider.checkCalls != 0 {
		t.Fatalf("gateway must not be called for an unknown invoice (calls=%d)", provider.checkCalls)
	}
}

func TestReconcileFlagsNeedsAttentionAfterAttempts(t *testing.T) {
	store := memory.NewPaymentIntentStore()
	provider := &paymentFake{id: "fake", currency: "USD", paid: true, amount: "1.00", cbCurrency: "USD", checkPaid: true}
	svc := NewService(Config{
		IntentStore: store, Registry: NewRegistry(nil, provider), Settler: failingSettler{},
		PublicBaseURL:     "https://gramsrv.example",
		TopupTiers:        []domain.StarsTopupTier{{Stars: 1000, Currency: "USD", Amount: 100}},
		SettleMaxAttempts: 2,
	})
	intent := openIntent(t, svc)
	if err := svc.ConfirmWebhook(context.Background(), "fake", nil, nil); err != nil {
		t.Fatalf("ConfirmWebhook: %v", err)
	}
	if n, _ := svc.ReconcileOnce(context.Background()); n != 0 {
		t.Fatalf("expected no settlement, got %d", n)
	}
	if n, _ := svc.ReconcileOnce(context.Background()); n != 0 {
		t.Fatalf("expected no settlement, got %d", n)
	}
	after, _, _ := svc.PaymentIntentByToken(context.Background(), intent.Token)
	if !after.NeedsAttention || after.SettleAttempts < 2 {
		t.Fatalf("intent should need attention after repeated failures: %+v", after)
	}
	queued, _ := store.PaidUnsettledPaymentIntents(context.Background(), 10)
	if len(queued) != 0 {
		t.Fatalf("flagged intent must leave the sweep queue, got %d", len(queued))
	}
}

func TestReconcileExpiresPendingIntents(t *testing.T) {
	store := memory.NewPaymentIntentStore()
	now := int(time.Now().Unix())
	if _, err := store.CreatePaymentIntent(context.Background(), domain.PaymentIntent{
		Token: "stale", FormID: 1, BuyerUserID: 7, Product: domain.PaymentProductStarsTopup,
		Provider: "fake", ChargeCurrency: "USD", ChargeAmount: "1.00",
		Status: domain.PaymentIntentPending, CreatedAt: now - 3600, ExpiresAt: now - 10,
	}); err != nil {
		t.Fatalf("seed intent: %v", err)
	}
	svc := newSvc(store, &paymentFake{id: "fake", currency: "USD"}, noopSettler{})
	if _, err := svc.ReconcileOnce(context.Background()); err != nil {
		t.Fatalf("ReconcileOnce: %v", err)
	}
	after, _, _ := svc.PaymentIntentByToken(context.Background(), "stale")
	if after.Status != domain.PaymentIntentExpired {
		t.Fatalf("stale intent should expire, got %+v", after)
	}
}

func TestConfirmWebhookAcceptsLateCallbackAfterExpiry(t *testing.T) {
	store := memory.NewPaymentIntentStore()
	provider := &paymentFake{id: "fake", currency: "USD", paid: true, amount: "1.00", cbCurrency: "USD", checkPaid: true}
	svc := newSvc(store, provider, noopSettler{})
	intent := openIntent(t, svc)

	// Force the intent past its TTL (as the sweep would).
	if _, err := store.ExpirePendingPaymentIntents(context.Background(), int(time.Now().Unix())+1_000_000, 10); err != nil {
		t.Fatalf("expire: %v", err)
	}
	expired, _, _ := svc.PaymentIntentByToken(context.Background(), intent.Token)
	if expired.Status != domain.PaymentIntentExpired {
		t.Fatalf("intent should be expired, got %+v", expired)
	}

	// A callback that arrives after expiry must still be accepted...
	if err := svc.ConfirmWebhook(context.Background(), "fake", nil, nil); err != nil {
		t.Fatalf("late callback should be accepted: %v", err)
	}
	paid, _, _ := svc.PaymentIntentByToken(context.Background(), intent.Token)
	if !paid.Paid() {
		t.Fatalf("late callback should mark the intent paid: %+v", paid)
	}
	// ...and the reconciler settles it.
	if n, err := svc.ReconcileOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("late-paid intent should settle: n=%d err=%v", n, err)
	}
}

func TestConfirmWebhookRejectsMissingVerifiedAmount(t *testing.T) {
	store := memory.NewPaymentIntentStore()
	// The signed callback claims the full amount, but Check returns no amount;
	// the callback fields must not be copied into the verified result.
	provider := &paymentFake{id: "fake", currency: "USD", paid: true, amount: "1.00", cbCurrency: "USD", checkPaid: true, checkNoAmount: true}
	svc := newSvc(store, provider, noopSettler{})
	intent := openIntent(t, svc)

	if err := svc.ConfirmWebhook(context.Background(), "fake", nil, nil); err == nil {
		t.Fatal("expected a verified result without amount/currency to be rejected")
	}
	after, _, _ := svc.PaymentIntentByToken(context.Background(), intent.Token)
	if after.Paid() {
		t.Fatalf("intent without verified amount must stay pending: %+v", after)
	}
}

func TestCallbackCoversIntentFailsClosed(t *testing.T) {
	intent := domain.PaymentIntent{ChargeAmount: "1.00", ChargeCurrency: "RUB"}
	if callbackCoversIntent(intent, Callback{Amount: "", Currency: "RUB"}) {
		t.Fatal("blank amount must be rejected")
	}
	if callbackCoversIntent(intent, Callback{Amount: "1.00", Currency: ""}) {
		t.Fatal("blank currency must be rejected")
	}
	if callbackCoversIntent(intent, Callback{Amount: "1.00", Currency: "USD"}) {
		t.Fatal("mismatched currency must be rejected")
	}
	if callbackCoversIntent(intent, Callback{Amount: "not-a-number", Currency: "RUB"}) {
		t.Fatal("unparsable amount must be rejected")
	}
	if callbackCoversIntent(intent, Callback{Amount: "NaN", Currency: "RUB"}) {
		t.Fatal("non-finite amount must be rejected")
	}
}

func TestCallbackCoversIntentNormalizesCurrency(t *testing.T) {
	intent := domain.PaymentIntent{ChargeAmount: "1.00", ChargeCurrency: "RUB"}
	if !callbackCoversIntent(intent, Callback{Amount: "1.00", Currency: "643"}) {
		t.Fatal("ISO numeric currency should compare equal to RUB")
	}
	if callbackCoversIntent(intent, Callback{Amount: "0.50", Currency: "643"}) {
		t.Fatal("underpayment in numeric currency must be rejected")
	}
}

func TestCreateCheckoutRoutesByCurrency(t *testing.T) {
	store := memory.NewPaymentIntentStore()
	usd := &paymentFake{id: "usd", currency: "USD"}
	rub := &paymentFake{id: "rub", currency: "RUB"}
	svc := NewService(Config{
		IntentStore: store, Registry: NewRegistry(nil, usd, rub), Settler: noopSettler{},
		PublicBaseURL: "https://gramsrv.example", USDToRUB: 90,
		TopupTiers: []domain.StarsTopupTier{{Stars: 1000, Currency: "USD", Amount: 100}},
	})
	res, err := svc.CreateCheckout(context.Background(), domain.PaymentCheckoutRequest{
		BuyerUserID: 7, FormID: 5, Product: domain.PaymentProductPremium,
		Stars: 1000, Currency: "RUB", Amount: 9000,
	})
	if err != nil {
		t.Fatalf("CreateCheckout: %v", err)
	}
	if res.Provider != "rub" {
		t.Fatalf("expected RUB gateway, got %q", res.Provider)
	}
}
