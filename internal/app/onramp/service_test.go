package onramp

import (
	"context"
	"errors"
	"testing"

	"telesrv/internal/domain"
)

type fakeGateway struct {
	last ChargeRequest
	next Charge
	err  error
}

func (g *fakeGateway) Create(_ context.Context, req ChargeRequest) (Charge, error) {
	g.last = req
	return g.next, g.err
}

func TestOnrampServiceMetadataAndSession(t *testing.T) {
	gateway := &fakeGateway{next: Charge{ProviderPaymentID: "inv-1", PayURL: "https://pay.example/inv-1", ExpiresAt: 123}}
	svc := New([]Provider{{
		ID: "cryptobot", Name: "CryptoBot", Currency: "USD", Crypto: []string{"TON", "USDT"},
		Base: []string{"USD"}, MinAmount: "1", MaxAmount: "5000", Methods: []string{"card"},
		Gateway: gateway,
	}})

	if !svc.Available() {
		t.Fatal("Available() = false")
	}
	providers := svc.Providers()
	if len(providers) != 1 || providers[0].ID != "cryptobot" || !providers[0].SupportsLimits || !providers[0].SupportsBaseCurrencies || providers[0].SupportsQuote {
		t.Fatalf("providers = %+v", providers)
	}
	availability := svc.Availability()
	if !availability.Allowed || !availability.BuyAllowed || len(availability.Methods) != 1 {
		t.Fatalf("availability = %+v", availability)
	}
	base, err := svc.BaseCurrencies("cryptobot", "TON")
	if err != nil || len(base) != 1 || base[0] != "USD" {
		t.Fatalf("BaseCurrencies = %v err=%v", base, err)
	}
	if _, err := svc.BaseCurrencies("cryptobot", "DOGE"); !errors.Is(err, ErrOnrampInvalid) {
		t.Fatalf("unknown crypto err = %v", err)
	}
	limits, supported, err := svc.Limits("cryptobot", "TON", "USD", "card")
	if err != nil || !supported || limits.BaseMinAmount != "1" || limits.BaseMaxAmount != "5000" {
		t.Fatalf("Limits = %+v supported=%v err=%v", limits, supported, err)
	}

	session, err := svc.CreateSession(context.Background(), domain.OnrampSessionRequest{
		UserID: 42, Provider: "cryptobot", CryptoCurrency: "TON", Address: "EQabc", BaseAmount: "20",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if session.Provider != "cryptobot" || session.SessionID != "inv-1" || session.URL != "https://pay.example/inv-1" || session.ExpiresDate != 123 {
		t.Fatalf("session = %+v", session)
	}
	if gateway.last.Amount != "20" || gateway.last.Currency != "USD" || gateway.last.BuyerUserID != 42 {
		t.Fatalf("gateway request = %+v", gateway.last)
	}

	if _, err := svc.CreateSession(context.Background(), domain.OnrampSessionRequest{UserID: 42, Provider: "nope", Address: "EQ", BaseAmount: "1"}); !errors.Is(err, ErrOnrampInvalid) {
		t.Fatalf("unknown provider session err = %v", err)
	}
	if _, err := svc.CreateSession(context.Background(), domain.OnrampSessionRequest{UserID: 42, Provider: "cryptobot", Address: "", BaseAmount: "1"}); !errors.Is(err, ErrOnrampInvalid) {
		t.Fatalf("missing address err = %v", err)
	}
}

func TestOnrampServiceUnavailableWithoutProviders(t *testing.T) {
	svc := New(nil)
	if svc.Available() {
		t.Fatal("Available() = true with no providers")
	}
	if availability := svc.Availability(); availability.Allowed || availability.BuyAllowed {
		t.Fatalf("availability = %+v, want not allowed", availability)
	}
	if _, err := svc.BaseCurrencies("cryptobot", "TON"); !errors.Is(err, ErrOnrampUnavailable) {
		t.Fatalf("BaseCurrencies err = %v, want unavailable", err)
	}
	if _, err := svc.CreateSession(context.Background(), domain.OnrampSessionRequest{UserID: 1, Provider: "cryptobot", Address: "EQ", BaseAmount: "1"}); !errors.Is(err, ErrOnrampUnavailable) {
		t.Fatalf("CreateSession err = %v, want unavailable", err)
	}
}
