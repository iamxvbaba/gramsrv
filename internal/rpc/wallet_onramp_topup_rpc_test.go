package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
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

// A createOnrampSession with a converged crypto amount opens a wallet_topup
// payment intent, so the payment reconciler credits the wallet on settlement.
func TestOnrampCreateSessionOpensWalletTopupIntent(t *testing.T) {
	providers := &paymentProvidersRecorder{}
	r := New(Config{}, Deps{
		Wallet:           onrampTestWallet{},
		Onramp:           onrampapp.New(nil),
		PaymentProviders: providers,
	}, zaptest.NewLogger(t), clock.System)
	ctx := WithAuthKeyID(WithUserID(context.Background(), 42), [8]byte{1})

	req := &tg.PaymentsCreateOnrampSessionRequest{Provider: "cryptobot", CryptoCurrency: "TON", Address: "EQabc"}
	req.SetBaseCurrency("USD")
	req.SetBaseAmount("20")
	req.SetCryptoAmount("0.5")
	raw, err := r.onPaymentsCreateOnrampSession(ctx, req)
	if err != nil {
		t.Fatalf("createOnrampSession: %v", err)
	}
	session := raw.(*tg.OnrampSession)
	if session.SessionID != "tok-1" || session.URL != "https://pay.example/tok-1" {
		t.Fatalf("session = %#v", session)
	}
	if providers.got.Product != domain.PaymentProductWalletTopup || providers.got.Provider != "cryptobot" ||
		providers.got.Amount != 2000 || providers.got.CryptoAmountNanoton != 500_000_000 || providers.got.BuyerUserID != 42 {
		t.Fatalf("wallet topup checkout = %#v", providers.got)
	}
}
