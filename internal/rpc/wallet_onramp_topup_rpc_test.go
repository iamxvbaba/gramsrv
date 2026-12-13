package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"go.uber.org/zap/zaptest"

	onrampapp "telesrv/internal/app/onramp"
	"telesrv/internal/domain"
)

// paymentProvidersRecorder captures the wallet-topup checkout the on-ramp RPC
// opens through the payment-provider layer.
type paymentProvidersRecorder struct {
	PaymentProvidersService
	got domain.PaymentCheckoutRequest
}

func (r *paymentProvidersRecorder) Available() bool { return true }

func (r *paymentProvidersRecorder) CreateCheckout(_ context.Context, req domain.PaymentCheckoutRequest) (domain.PaymentCheckoutResult, error) {
	r.got = req
	return domain.PaymentCheckoutResult{Token: "tok-1", Provider: req.Provider, PayURL: "https://pay.example/tok-1"}, nil
}

// onrampTopupRouter wires a provider priced at 0.25 TON per USD (250_000_000
// nanoton per whole unit) plus the recording payment-provider layer.
func onrampTopupRouter(t *testing.T) (*Router, *paymentProvidersRecorder) {
	t.Helper()
	providers := &paymentProvidersRecorder{}
	r := New(Config{}, Deps{
		Wallet: onrampTestWallet{},
		Onramp: onrampapp.New([]onrampapp.Provider{{
			ID: "cryptobot", Name: "CryptoBot", Currency: "USD", Crypto: []string{"TON"},
			Base: []string{"USD"}, MinAmount: "1", MaxAmount: "5000", NanotonPerUnit: 250_000_000,
		}}),
		PaymentProviders: providers,
	}, zaptest.NewLogger(t), clock.System)
	return r, providers
}

// A createOnrampSession opens a wallet_topup intent whose credited amount is
// derived server-side from the charge, so the payment reconciler credits the
// wallet on settlement.
func TestOnrampCreateSessionOpensWalletTopupIntent(t *testing.T) {
	r, providers := onrampTopupRouter(t)
	ctx := WithAuthKeyID(WithUserID(context.Background(), 42), [8]byte{1})

	req := &tg.PaymentsCreateOnrampSessionRequest{Provider: "cryptobot", CryptoCurrency: "TON", Address: "EQabc"}
	req.SetBaseCurrency("USD")
	req.SetBaseAmount("20")
	// A hostile client inflates the crypto amount; it must be ignored.
	req.SetCryptoAmount("1000000")
	raw, err := r.onPaymentsCreateOnrampSession(ctx, req)
	if err != nil {
		t.Fatalf("createOnrampSession: %v", err)
	}
	session := raw.(*tg.OnrampSession)
	if session.SessionID != "tok-1" || session.URL != "https://pay.example/tok-1" {
		t.Fatalf("session = %#v", session)
	}
	// 20 USD = 2000 minor units; 2000 * 250_000_000 / 100 = 5 TON.
	if providers.got.Product != domain.PaymentProductWalletTopup || providers.got.Provider != "cryptobot" ||
		providers.got.Amount != 2000 || providers.got.CryptoAmountNanoton != 5_000_000_000 || providers.got.BuyerUserID != 42 {
		t.Fatalf("wallet topup checkout = %#v", providers.got)
	}
}

// The session is rejected for a base currency the price was not scoped to, and
// for an amount outside the provider's declared limits.
func TestOnrampCreateSessionEnforcesCurrencyAndLimits(t *testing.T) {
	r, _ := onrampTopupRouter(t)
	ctx := WithAuthKeyID(WithUserID(context.Background(), 42), [8]byte{1})
	send := func(currency, amount string) error {
		req := &tg.PaymentsCreateOnrampSessionRequest{Provider: "cryptobot", CryptoCurrency: "TON", Address: "EQabc"}
		req.SetBaseCurrency(currency)
		req.SetBaseAmount(amount)
		_, err := r.onPaymentsCreateOnrampSession(ctx, req)
		return err
	}
	if err := send("EUR", "20"); !tgerr.Is(err, "METHOD_INVALID") {
		t.Fatalf("unpriced currency err = %v, want METHOD_INVALID", err)
	}
	if err := send("USD", "0.5"); !tgerr.Is(err, "INPUT_REQUEST_INVALID") {
		t.Fatalf("below-minimum err = %v, want INPUT_REQUEST_INVALID", err)
	}
	if err := send("USD", "6000"); !tgerr.Is(err, "INPUT_REQUEST_INVALID") {
		t.Fatalf("above-maximum err = %v, want INPUT_REQUEST_INVALID", err)
	}
	if err := send("USD", "20"); err != nil {
		t.Fatalf("in-range err = %v", err)
	}
}

// A declared minimum of zero bounds nothing: it must not reject every amount.
// The zero amount itself is still refused.
func TestOnrampCreateSessionAcceptsZeroMinimum(t *testing.T) {
	for _, min := range []string{"0", "0.00", ".0"} {
		r := New(Config{}, Deps{
			Wallet: onrampTestWallet{},
			Onramp: onrampapp.New([]onrampapp.Provider{{
				ID: "cryptobot", Name: "CryptoBot", Currency: "USD", Crypto: []string{"TON"},
				Base: []string{"USD"}, MinAmount: min, MaxAmount: "5000", NanotonPerUnit: 250_000_000,
			}}),
			PaymentProviders: &paymentProvidersRecorder{},
		}, zaptest.NewLogger(t), clock.System)
		ctx := WithAuthKeyID(WithUserID(context.Background(), 42), [8]byte{1})
		send := func(amount string) error {
			req := &tg.PaymentsCreateOnrampSessionRequest{Provider: "cryptobot", CryptoCurrency: "TON", Address: "EQabc"}
			req.SetBaseCurrency("USD")
			req.SetBaseAmount(amount)
			_, err := r.onPaymentsCreateOnrampSession(ctx, req)
			return err
		}
		if err := send("20"); err != nil {
			t.Fatalf("min %q: in-range err = %v", min, err)
		}
		if err := send("6000"); !tgerr.Is(err, "INPUT_REQUEST_INVALID") {
			t.Fatalf("min %q: above-maximum err = %v, want INPUT_REQUEST_INVALID", min, err)
		}
		if err := send("0"); !tgerr.Is(err, "INPUT_REQUEST_INVALID") {
			t.Fatalf("min %q: zero amount err = %v, want INPUT_REQUEST_INVALID", min, err)
		}
	}
}

// A client cannot route a top-up to an address it does not control.
func TestOnrampCreateSessionRejectsForeignAddress(t *testing.T) {
	r, _ := onrampTopupRouter(t)
	ctx := WithAuthKeyID(WithUserID(context.Background(), 42), [8]byte{1})
	req := &tg.PaymentsCreateOnrampSessionRequest{Provider: "cryptobot", CryptoCurrency: "TON", Address: "EQsomeoneelse"}
	req.SetBaseCurrency("USD")
	req.SetBaseAmount("20")
	if _, err := r.onPaymentsCreateOnrampSession(ctx, req); !tgerr.Is(err, "WALLET_ADDRESS_INVALID") {
		t.Fatalf("foreign address err = %v, want WALLET_ADDRESS_INVALID", err)
	}
}

// The credited asset must be TON (the only asset the internal wallet holds).
func TestOnrampCreateSessionRequiresTon(t *testing.T) {
	r, providers := onrampTopupRouter(t)
	ctx := WithAuthKeyID(WithUserID(context.Background(), 42), [8]byte{1})
	req := &tg.PaymentsCreateOnrampSessionRequest{Provider: "cryptobot", CryptoCurrency: "USDT", Address: "EQabc"}
	req.SetBaseCurrency("USD")
	req.SetBaseAmount("20")
	if _, err := r.onPaymentsCreateOnrampSession(ctx, req); !tgerr.Is(err, "METHOD_INVALID") {
		t.Fatalf("non-TON err = %v, want METHOD_INVALID", err)
	}
	_ = providers
}

// Without a server-side price the handler fails closed instead of trusting a
// client crypto amount or opening an unaccounted invoice.
func TestOnrampCreateSessionFailsClosedWithoutRate(t *testing.T) {
	providers := &paymentProvidersRecorder{}
	r := New(Config{}, Deps{
		Wallet: onrampTestWallet{},
		Onramp: onrampapp.New([]onrampapp.Provider{{
			ID: "cryptobot", Name: "CryptoBot", Currency: "USD", Crypto: []string{"TON"}, Base: []string{"USD"},
		}}),
		PaymentProviders: providers,
	}, zaptest.NewLogger(t), clock.System)
	ctx := WithAuthKeyID(WithUserID(context.Background(), 42), [8]byte{1})
	req := &tg.PaymentsCreateOnrampSessionRequest{Provider: "cryptobot", CryptoCurrency: "TON", Address: "EQabc"}
	req.SetBaseCurrency("USD")
	req.SetBaseAmount("20")
	if _, err := r.onPaymentsCreateOnrampSession(ctx, req); !tgerr.Is(err, "WALLET_UNAVAILABLE") {
		t.Fatalf("no-rate err = %v, want WALLET_UNAVAILABLE", err)
	}
	if providers.got.Product != "" {
		t.Fatalf("checkout opened without a price: %#v", providers.got)
	}
}

// Without the payment-provider layer there is no credit path, so the handler
// fails closed rather than falling back to an unaccounted direct invoice.
func TestOnrampCreateSessionFailsClosedWithoutPaymentProviders(t *testing.T) {
	r := New(Config{}, Deps{
		Wallet: onrampTestWallet{},
		Onramp: onrampapp.New([]onrampapp.Provider{{
			ID: "cryptobot", Name: "CryptoBot", Currency: "USD", Crypto: []string{"TON"},
			Base: []string{"USD"}, NanotonPerUnit: 250_000_000,
		}}),
	}, zaptest.NewLogger(t), clock.System)
	ctx := WithAuthKeyID(WithUserID(context.Background(), 42), [8]byte{1})
	req := &tg.PaymentsCreateOnrampSessionRequest{Provider: "cryptobot", CryptoCurrency: "TON", Address: "EQabc"}
	req.SetBaseCurrency("USD")
	req.SetBaseAmount("20")
	if _, err := r.onPaymentsCreateOnrampSession(ctx, req); !tgerr.Is(err, "WALLET_UNAVAILABLE") {
		t.Fatalf("no-provider err = %v, want WALLET_UNAVAILABLE", err)
	}
}
