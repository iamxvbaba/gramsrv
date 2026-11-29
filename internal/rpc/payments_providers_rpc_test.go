package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap/zaptest"

	"telesrv/internal/domain"
)

type fakePaymentProviders struct {
	available bool
	tiers     []domain.StarsTopupTier
	intent    domain.PaymentIntent
	found     bool
}

func (f *fakePaymentProviders) Available() bool { return f.available }
func (f *fakePaymentProviders) TopupOptions() []domain.StarsTopupTier {
	return f.tiers
}
func (f *fakePaymentProviders) CreateCheckout(context.Context, domain.PaymentCheckoutRequest) (domain.PaymentCheckoutResult, error) {
	return domain.PaymentCheckoutResult{Token: "tok", Provider: "cryptobot", PayURL: "https://pay.example/tok"}, nil
}
func (f *fakePaymentProviders) PaymentIntentByToken(context.Context, string) (domain.PaymentIntent, bool, error) {
	return f.intent, f.found, nil
}

func paymentProvidersRouter(t *testing.T, providers PaymentProvidersService) *Router {
	t.Helper()
	return New(Config{}, Deps{PaymentProviders: providers}, zaptest.NewLogger(t), clock.System)
}

func TestStarsTopupOptionsUseProviderCatalog(t *testing.T) {
	svc := &fakePaymentProviders{available: true, tiers: []domain.StarsTopupTier{{Stars: 500, Currency: "RUB", Amount: 4500}}}
	r := paymentProvidersRouter(t, svc)
	options := r.starsTopupOptions()
	if len(options) != 1 || options[0].Currency != "RUB" || options[0].Stars != 500 || options[0].Amount != 4500 {
		t.Fatalf("unexpected options: %+v", options)
	}

	// Without a provider the dev catalog is the fallback.
	r = paymentProvidersRouter(t, &fakePaymentProviders{})
	options = r.starsTopupOptions()
	if len(options) != len(devStarsTopupOptions()) || options[0].Currency != "USD" {
		t.Fatalf("expected dev fallback, got %+v", options)
	}
}

func TestProviderCredentialTokenBindsForm(t *testing.T) {
	creds := &tg.InputPaymentCredentials{Data: tg.DataJSON{Data: `{"type":"telesrv_provider","intent":"tok-9","form_id":"7"}`}}
	if token, ok := providerCredentialToken(creds, 7); !ok || token != "tok-9" {
		t.Fatalf("expected token, got %q ok=%v", token, ok)
	}
	if _, ok := providerCredentialToken(creds, 8); ok {
		t.Fatal("form mismatch should be rejected")
	}
	if _, ok := providerCredentialToken(&tg.InputPaymentCredentials{Data: tg.DataJSON{Data: `{"type":"telesrv_dev","intent":"x","form_id":"7"}`}}, 7); ok {
		t.Fatal("dev marker should not be a provider token")
	}
}

func TestAuthorizePaymentFormRequiresPaidIntent(t *testing.T) {
	creds := &tg.InputPaymentCredentials{Data: tg.DataJSON{Data: `{"type":"telesrv_provider","intent":"tok-9","form_id":"7"}`}}
	req := &tg.PaymentsSendPaymentFormRequest{FormID: 7, Credentials: creds}
	ctx := context.Background()

	paid := &fakePaymentProviders{available: true, found: true, intent: domain.PaymentIntent{
		Token: "tok-9", BuyerUserID: 9, FormID: 7, Status: domain.PaymentIntentPaid,
	}}
	r := paymentProvidersRouter(t, paid)
	if err := r.authorizePaymentForm(ctx, 9, req); err != nil {
		t.Fatalf("paid intent should authorize: %v", err)
	}
	if err := r.authorizePaymentForm(ctx, 10, req); err == nil {
		t.Fatal("different buyer should be rejected")
	}

	pending := &fakePaymentProviders{available: true, found: true, intent: domain.PaymentIntent{
		Token: "tok-9", BuyerUserID: 9, FormID: 7, Status: domain.PaymentIntentPending,
	}}
	r = paymentProvidersRouter(t, pending)
	if err := r.authorizePaymentForm(ctx, 9, req); err == nil {
		t.Fatal("unpaid intent should be rejected")
	}
}
