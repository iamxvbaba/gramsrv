package rpc

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"

	onrampapp "telesrv/internal/app/onramp"
	"telesrv/internal/domain"
)

// The on-ramp family (payments.getOnramp*/createOnrampSession) is served from
// the configured gateways via app/onramp. Without a wired r.deps.Onramp the
// methods keep their historical fail-closed answers.

// onrampRequestPaymentMethod reads the optional payment method field.
func onrampRequestPaymentMethod(method string, _ bool) string { return method }

func onrampErr(err error) error {
	switch {
	case errors.Is(err, onrampapp.ErrOnrampUnavailable):
		return tgerr.New(400, "WALLET_UNAVAILABLE")
	case errors.Is(err, onrampapp.ErrOnrampUnsupported):
		return tgerr.New(400, "METHOD_INVALID")
	default:
		return inputRequestInvalidErr()
	}
}

// tgOnrampProviders projects the configured providers.
func (r *Router) tgOnrampProviders() []tg.OnrampProviderInfo {
	out := []tg.OnrampProviderInfo{}
	if r.deps.Onramp == nil {
		return out
	}
	for _, p := range r.deps.Onramp.Providers() {
		info := tg.OnrampProviderInfo{
			ID:               p.ID,
			Name:             p.Name,
			CryptoCurrencies: append([]string(nil), p.Crypto...),
		}
		if p.SupportsBaseCurrencies {
			info.SetSupportsBaseCurrencies(true)
		}
		if p.SupportsLimits {
			info.SetSupportsLimits(true)
		}
		if p.SupportsQuote {
			info.SetSupportsQuote(true)
		}
		out = append(out, info)
	}
	return out
}

func (r *Router) onPaymentsGetOnrampAvailability(ctx context.Context) (any, error) {
	if _, _, err := r.walletCaller(ctx, "onramp", 60); err != nil {
		return nil, err
	}
	out := &tg.OnrampAvailability{Methods: []tg.OnrampMethodAvailability{}}
	if r.deps.Onramp == nil || !r.deps.Onramp.Available() {
		return out, nil
	}
	availability := r.deps.Onramp.Availability()
	if availability.Allowed {
		out.SetAllowed(true)
	}
	if availability.BuyAllowed {
		out.SetBuyAllowed(true)
	}
	if availability.State != "" {
		out.SetState(availability.State)
	}
	for _, method := range availability.Methods {
		entry := tg.OnrampMethodAvailability{PaymentMethod: method.PaymentMethod}
		if method.Available {
			entry.SetAvailable(true)
		}
		out.Methods = append(out.Methods, entry)
	}
	return out, nil
}

func (r *Router) onPaymentsGetOnrampBaseCurrencies(ctx context.Context, req *tg.PaymentsGetOnrampBaseCurrenciesRequest) (any, error) {
	if _, _, err := r.walletCaller(ctx, "onramp", 60); err != nil {
		return nil, err
	}
	if r.deps.Onramp == nil {
		return []string{}, nil
	}
	base, err := r.deps.Onramp.BaseCurrencies(req.Provider, req.CryptoCurrency)
	if err != nil {
		return nil, onrampErr(err)
	}
	return base, nil
}

func (r *Router) onPaymentsGetOnrampLimits(ctx context.Context, req *tg.PaymentsGetOnrampLimitsRequest) (any, error) {
	if _, _, err := r.walletCaller(ctx, "onramp", 60); err != nil {
		return nil, err
	}
	if r.deps.Onramp == nil {
		return nil, tgerr.New(400, "WALLET_UNAVAILABLE")
	}
	limits, supported, err := r.deps.Onramp.Limits(req.Provider, req.CryptoCurrency, req.BaseCurrency, onrampRequestPaymentMethod(req.GetPaymentMethod()))
	if err != nil {
		return nil, onrampErr(err)
	}
	if !supported {
		return nil, tgerr.New(400, "METHOD_INVALID")
	}
	return &tg.OnrampLimits{
		BaseCurrency:    limits.BaseCurrency,
		BaseMinAmount:   limits.BaseMinAmount,
		BaseMaxAmount:   limits.BaseMaxAmount,
		CryptoMinAmount: limits.CryptoMinAmount,
		CryptoMaxAmount: limits.CryptoMaxAmount,
		PaymentMethod:   limits.PaymentMethod,
	}, nil
}

func (r *Router) onPaymentsGetOnrampQuote(ctx context.Context, req *tg.PaymentsGetOnrampQuoteRequest) (any, error) {
	if _, _, err := r.walletCaller(ctx, "onramp", 60); err != nil {
		return nil, err
	}
	if r.deps.Onramp == nil {
		return nil, tgerr.New(400, "WALLET_UNAVAILABLE")
	}
	baseAmount, _ := req.GetBaseAmount()
	cryptoAmount, _ := req.GetCryptoAmount()
	quote, supported, err := r.deps.Onramp.Quote(domain.OnrampQuoteRequest{
		Provider:       req.Provider,
		CryptoCurrency: req.CryptoCurrency,
		BaseCurrency:   req.BaseCurrency,
		BaseAmount:     baseAmount,
		CryptoAmount:   cryptoAmount,
		PaymentMethod:  onrampRequestPaymentMethod(req.GetPaymentMethod()),
	})
	if err != nil {
		return nil, onrampErr(err)
	}
	if !supported {
		return nil, tgerr.New(400, "METHOD_INVALID")
	}
	return &tg.OnrampQuote{
		BaseCurrency:     quote.BaseCurrency,
		BaseAmount:       quote.BaseAmount,
		CryptoCurrency:   quote.CryptoCurrency,
		CryptoAmount:     quote.CryptoAmount,
		CryptoPrice:      quote.CryptoPrice,
		FeeAmount:        quote.FeeAmount,
		ExtraFeeAmount:   quote.ExtraFeeAmount,
		NetworkFeeAmount: quote.NetworkFeeAmount,
		TotalAmount:      quote.TotalAmount,
		PaymentMethod:    quote.PaymentMethod,
		ExpiresDate:      quote.ExpiresDate,
	}, nil
}

func (r *Router) onPaymentsCreateOnrampSession(ctx context.Context, req *tg.PaymentsCreateOnrampSessionRequest) (any, error) {
	uid, _, err := r.walletCaller(ctx, "onramp", 30)
	if err != nil {
		return nil, err
	}
	if r.deps.Onramp == nil {
		return nil, tgerr.New(400, "WALLET_UNAVAILABLE")
	}
	address := strings.TrimSpace(req.Address)
	if address == "" {
		return nil, peerIDInvalidErr()
	}
	baseCurrency, _ := req.GetBaseCurrency()
	baseAmount, _ := req.GetBaseAmount()
	cryptoAmount, _ := req.GetCryptoAmount()
	memo, _ := req.GetMemo()
	theme, _ := req.GetTheme()
	successURL, _ := req.GetSuccessReturnURL()
	failURL, _ := req.GetFailReturnURL()

	// Preferred: open a wallet_topup intent so the payment reconciler credits the
	// buyer's wallet once the gateway confirms. Falls back to a direct gateway
	// session when the payment-provider layer is absent or the amounts cannot be
	// converted.
	if r.deps.PaymentProviders != nil && r.deps.PaymentProviders.Available() {
		if amountMinor, minorOK := onrampBaseMinorUnits(baseCurrency, baseAmount); minorOK {
			if nanoton, nanoOK := onrampCryptoNanoton(cryptoAmount); nanoOK {
				res, checkoutErr := r.deps.PaymentProviders.CreateCheckout(ctx, domain.PaymentCheckoutRequest{
					BuyerUserID: uid, Product: domain.PaymentProductWalletTopup, Provider: req.Provider,
					Currency: baseCurrency, Amount: amountMinor, CryptoAmountNanoton: nanoton,
					Title: "Wallet top-up", Description: "Wallet top-up", ReturnURL: successURL,
				})
				if checkoutErr == nil {
					return &tg.OnrampSession{Provider: res.Provider, SessionID: res.Token, URL: res.PayURL}, nil
				}
			}
		}
	}

	session, err := r.deps.Onramp.CreateSession(ctx, domain.OnrampSessionRequest{
		UserID:         uid,
		Provider:       req.Provider,
		CryptoCurrency: req.CryptoCurrency,
		Address:        address,
		PaymentMethod:  onrampRequestPaymentMethod(req.GetPaymentMethod()),
		BaseCurrency:   baseCurrency,
		BaseAmount:     baseAmount,
		CryptoAmount:   cryptoAmount,
		Memo:           memo,
		Theme:          theme,
		SuccessURL:     successURL,
		FailURL:        failURL,
	})
	if err != nil {
		return nil, onrampErr(err)
	}
	return &tg.OnrampSession{
		Provider:    session.Provider,
		SessionID:   session.SessionID,
		URL:         session.URL,
		ExpiresDate: session.ExpiresDate,
	}, nil
}

// onrampBaseMinorUnits converts a decimal fiat base amount to minor units
// (2 decimals), the form paymentproviders.CreateCheckout expects.
func onrampBaseMinorUnits(currency, amount string) (int64, bool) {
	value, err := strconv.ParseFloat(strings.TrimSpace(amount), 64)
	if err != nil || value <= 0 {
		return 0, false
	}
	minor := int64(value*100 + 0.5)
	if minor <= 0 {
		return 0, false
	}
	_ = currency
	return minor, true
}

// onrampCryptoNanoton converts a decimal TON amount to nanoton.
func onrampCryptoNanoton(amount string) (int64, bool) {
	value, err := strconv.ParseFloat(strings.TrimSpace(amount), 64)
	if err != nil || value <= 0 {
		return 0, false
	}
	nanoton := int64(value*1e9 + 0.5)
	if nanoton <= 0 {
		return 0, false
	}
	return nanoton, true
}
