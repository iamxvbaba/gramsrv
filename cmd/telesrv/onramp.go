package main

import (
	"context"

	onrampapp "telesrv/internal/app/onramp"
	appstargifts "telesrv/internal/app/stargifts"
	"telesrv/internal/config"
)

// onrampProvidersFromConfig maps the configured gateways to the on-ramp service.
// The Gateway is attached once a concrete gateway implementation is present (the
// paymentproviders stack); today providers carry metadata only, so listing and
// quotes/limits work and createOnrampSession fails closed.
func onrampProvidersFromConfig(cfgs []config.OnrampProviderConfig) []onrampapp.Provider {
	providers := make([]onrampapp.Provider, 0, len(cfgs))
	for _, cfg := range cfgs {
		providers = append(providers, onrampapp.Provider{
			ID: cfg.ID, Name: cfg.Name, Currency: cfg.Currency,
			Crypto: cfg.Crypto, Base: cfg.Base,
			MinAmount: cfg.MinAmount, MaxAmount: cfg.MaxAmount, Methods: cfg.Methods,
			CallbackURL: cfg.CallbackURL, Token: cfg.Token, SupportsQuote: cfg.SupportsQuote,
			// TODO(onramp-gateway): attach the paymentproviders gateway adapter.
			Gateway: nil,
		})
	}
	return providers
}

// onrampWalletCreditor credits a settled top-up into the user's internal TON
// wallet. It is the seam the payment reconciler calls once per gateway payment.
type onrampWalletCreditor struct{ gifts *appstargifts.Service }

func (c onrampWalletCreditor) CreditWallet(ctx context.Context, userID, amountNanoton int64, date int) (int64, error) {
	if c.gifts == nil {
		return 0, onrampapp.ErrOnrampUnavailable
	}
	return c.gifts.CreditWalletTon(ctx, userID, amountNanoton, date)
}
