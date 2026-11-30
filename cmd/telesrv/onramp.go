package main

import (
	"context"
	"strings"

	onrampapp "telesrv/internal/app/onramp"
	paymentproviders "telesrv/internal/app/paymentproviders"
	appstargifts "telesrv/internal/app/stargifts"
	"telesrv/internal/config"
)

// onrampProvidersFromConfig maps the configured on-ramp gateways. Each gateway's
// payment rail is taken from the configured paymentproviders by id, so a
// createOnrampSession opens a real invoice; a gateway with no matching payment
// provider is listed but its sessions fail closed.
func onrampProvidersFromConfig(cfgs []config.OnrampProviderConfig, gateways []paymentproviders.Provider) []onrampapp.Provider {
	byID := make(map[string]paymentproviders.Provider, len(gateways))
	for _, gateway := range gateways {
		byID[strings.ToLower(gateway.ID())] = gateway
	}
	providers := make([]onrampapp.Provider, 0, len(cfgs))
	for _, cfg := range cfgs {
		var gateway onrampapp.Gateway
		if rail, ok := byID[strings.ToLower(cfg.ID)]; ok {
			gateway = paymentProviderGateway{provider: rail}
		}
		providers = append(providers, onrampapp.Provider{
			ID: cfg.ID, Name: cfg.Name, Currency: cfg.Currency,
			Crypto: cfg.Crypto, Base: cfg.Base,
			MinAmount: cfg.MinAmount, MaxAmount: cfg.MaxAmount, Methods: cfg.Methods,
			CallbackURL: cfg.CallbackURL, Token: cfg.Token, SupportsQuote: cfg.SupportsQuote,
			Gateway: gateway,
		})
	}
	return providers
}

// paymentProviderGateway adapts a paymentproviders.Provider rail to the on-ramp
// Gateway seam.
type paymentProviderGateway struct{ provider paymentproviders.Provider }

func (g paymentProviderGateway) Create(ctx context.Context, req onrampapp.ChargeRequest) (onrampapp.Charge, error) {
	charge, err := g.provider.Create(ctx, paymentproviders.ChargeRequest{
		Token: req.Token, OrderID: req.OrderID, Amount: req.Amount, Currency: req.Currency,
		Description: req.Description, ReturnURL: req.ReturnURL, CallbackURL: req.CallbackURL,
		BuyerUserID: req.BuyerUserID, BuyerEmail: req.BuyerEmail,
	})
	if err != nil {
		return onrampapp.Charge{}, err
	}
	return onrampapp.Charge{
		ProviderPaymentID: charge.ProviderPaymentID,
		PayURL:            charge.PayURL,
		ExpiresAt:         charge.ExpiresAt,
	}, nil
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
