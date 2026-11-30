package main

import (
	onrampapp "telesrv/internal/app/onramp"
	"telesrv/internal/config"
)

// onrampProvidersFromConfig maps the configured on-ramp gateways to the on-ramp
// service. It carries only metadata and the server-side TON price: the
// wallet_topup payment intent is opened through the payment-provider stack by
// the RPC layer, so no invoice-creating gateway is attached here.
func onrampProvidersFromConfig(cfgs []config.OnrampProviderConfig) []onrampapp.Provider {
	providers := make([]onrampapp.Provider, 0, len(cfgs))
	for _, cfg := range cfgs {
		providers = append(providers, onrampapp.Provider{
			ID: cfg.ID, Name: cfg.Name, Currency: cfg.Currency,
			Crypto: cfg.Crypto, Base: cfg.Base,
			MinAmount: cfg.MinAmount, MaxAmount: cfg.MaxAmount, Methods: cfg.Methods,
			CallbackURL: cfg.CallbackURL, Token: cfg.Token,
			NanotonPerUnit: cfg.NanotonPerUnit,
		})
	}
	return providers
}
