package onramp

import (
	"errors"
	"testing"
)

func testService() *Service {
	return New([]Provider{{
		ID: "cryptobot", Name: "CryptoBot", Currency: "USD", Crypto: []string{"TON", "USDT"},
		Base: []string{"USD"}, MinAmount: "1", MaxAmount: "5000", Methods: []string{"card"},
		NanotonPerUnit: 250_000_000,
	}})
}

func TestOnrampServiceMetadata(t *testing.T) {
	svc := testService()
	if !svc.Available() {
		t.Fatal("Available() = false")
	}
	providers := svc.Providers()
	if len(providers) != 1 || providers[0].ID != "cryptobot" || !providers[0].SupportsLimits || !providers[0].SupportsBaseCurrencies {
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
}

// WalletTopupPrice returns the server-side price and its currency, and reports
// not-ok when the provider is unknown or has no price.
func TestOnrampWalletTopupPrice(t *testing.T) {
	svc := testService()
	if rate, currency, ok := svc.WalletTopupPrice("CryptoBot"); !ok || rate != 250_000_000 || currency != "USD" {
		t.Fatalf("WalletTopupPrice = %d %q ok=%v", rate, currency, ok)
	}
	if _, _, ok := svc.WalletTopupPrice("nope"); ok {
		t.Fatal("unknown provider reported a price")
	}
	unpriced := New([]Provider{{ID: "cryptobot", Currency: "USD", Crypto: []string{"TON"}}})
	if _, _, ok := unpriced.WalletTopupPrice("cryptobot"); ok {
		t.Fatal("unpriced provider reported a price")
	}
	if _, _, ok := New(nil).WalletTopupPrice("cryptobot"); ok {
		t.Fatal("service without providers reported a price")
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
}
