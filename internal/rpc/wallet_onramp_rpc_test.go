package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"go.uber.org/zap/zaptest"

	onrampapp "telesrv/internal/app/onramp"
)

// onrampTestWallet satisfies the walletCaller gate without implementing the
// whole wallet; the on-ramp handlers never call a wallet method.
type onrampTestWallet struct{ WalletService }

type onrampTestGateway struct{ next onrampapp.Charge }

func (g onrampTestGateway) Create(context.Context, onrampapp.ChargeRequest) (onrampapp.Charge, error) {
	return g.next, nil
}

func onrampTestRouter(t *testing.T, withProviders bool) *Router {
	t.Helper()
	deps := Deps{Wallet: onrampTestWallet{}}
	if withProviders {
		deps.Onramp = onrampapp.New([]onrampapp.Provider{{
			ID: "cryptobot", Name: "CryptoBot", Currency: "USD", Crypto: []string{"TON", "USDT"},
			Base: []string{"USD"}, MinAmount: "1", MaxAmount: "5000",
			Gateway: onrampTestGateway{next: onrampapp.Charge{ProviderPaymentID: "inv-9", PayURL: "https://pay.example/inv-9", ExpiresAt: 999}},
		}})
	}
	return New(Config{}, deps, zaptest.NewLogger(t), clock.System)
}

// payments.getOnramp* and createOnrampSession are served from the wired on-ramp
// gateway; without one they fail closed (availability not allowed, empty lists).
func TestOnrampRPCs(t *testing.T) {
	ctx := WithAuthKeyID(WithUserID(context.Background(), 42), [8]byte{1})

	r := onrampTestRouter(t, true)
	list := r.tgOnrampProviders()
	if len(list) != 1 || list[0].ID != "cryptobot" || len(list[0].CryptoCurrencies) != 2 {
		t.Fatalf("providers = %#v", list)
	}
	if !list[0].GetSupportsBaseCurrencies() || !list[0].GetSupportsLimits() {
		t.Fatalf("provider capability flags = %#v", list[0])
	}

	availabilityRaw, err := r.onPaymentsGetOnrampAvailability(ctx)
	if err != nil {
		t.Fatalf("onrampAvailability: %v", err)
	}
	availability := availabilityRaw.(*tg.OnrampAvailability)
	if !availability.GetAllowed() || !availability.GetBuyAllowed() || len(availability.Methods) != 1 {
		t.Fatalf("availability = %#v", availability)
	}

	baseRaw, err := r.onPaymentsGetOnrampBaseCurrencies(ctx, &tg.PaymentsGetOnrampBaseCurrenciesRequest{Provider: "cryptobot", CryptoCurrency: "TON"})
	if err != nil {
		t.Fatalf("onrampBaseCurrencies: %v", err)
	}
	if base := baseRaw.([]string); len(base) != 1 || base[0] != "USD" {
		t.Fatalf("base currencies = %v", baseRaw)
	}

	limitsRaw, err := r.onPaymentsGetOnrampLimits(ctx, &tg.PaymentsGetOnrampLimitsRequest{Provider: "cryptobot", CryptoCurrency: "TON", BaseCurrency: "USD"})
	if err != nil {
		t.Fatalf("onrampLimits: %v", err)
	}
	if limits := limitsRaw.(*tg.OnrampLimits); limits.BaseMinAmount != "1" || limits.BaseMaxAmount != "5000" {
		t.Fatalf("limits = %#v", limitsRaw)
	}

	sessionReq := &tg.PaymentsCreateOnrampSessionRequest{Provider: "cryptobot", CryptoCurrency: "TON", Address: "EQabc"}
	sessionReq.SetBaseAmount("20")
	sessionRaw, err := r.onPaymentsCreateOnrampSession(ctx, sessionReq)
	if err != nil {
		t.Fatalf("createOnrampSession: %v", err)
	}
	session := sessionRaw.(*tg.OnrampSession)
	if session.Provider != "cryptobot" || session.SessionID != "inv-9" || session.URL != "https://pay.example/inv-9" || session.ExpiresDate != 999 {
		t.Fatalf("session = %#v", session)
	}

	// Without a wired on-ramp the same methods fail closed.
	closed := onrampTestRouter(t, false)
	if got := closed.tgOnrampProviders(); len(got) != 0 {
		t.Fatalf("no-gateway providers = %#v", got)
	}
	closedAvailability, err := closed.onPaymentsGetOnrampAvailability(ctx)
	if err != nil {
		t.Fatalf("no-gateway availability: %v", err)
	}
	if closedAvailability.(*tg.OnrampAvailability).GetAllowed() {
		t.Fatal("no-gateway availability allowed")
	}
	if _, err := closed.onPaymentsCreateOnrampSession(ctx, sessionReq); !tgerr.Is(err, "WALLET_UNAVAILABLE") {
		t.Fatalf("no-gateway session err = %v, want WALLET_UNAVAILABLE", err)
	}
}
