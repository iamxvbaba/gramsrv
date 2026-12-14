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
	"telesrv/internal/ton"
)

// The on-ramp family (payments.getOnramp*/createOnrampSession) is served from
// the configured gateways via app/onramp. Without a wired r.deps.Onramp the
// methods keep their historical fail-closed answers.

// onrampRequestPaymentMethod reads the optional payment method field.
func onrampRequestPaymentMethod(method string, _ bool) string { return method }

// maxOnrampInt64 bounds the wallet-topup rate multiply.
const maxOnrampInt64 = int64(1<<63 - 1)

func onrampErr(err error) error {
	switch {
	case errors.Is(err, onrampapp.ErrOnrampUnavailable):
		return tgerr.New(400, "WALLET_UNAVAILABLE")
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
	// The top-up credits the caller's internal TON wallet (a ledger write, not an
	// on-chain delivery), so the declared destination must be the caller's own
	// bound wallet — a client cannot route a top-up to an address it does not
	// control. Fails closed when the wallet layer is off.
	if r.deps.Wallet == nil {
		return nil, tgerr.New(400, "WALLET_UNAVAILABLE")
	}
	links, err := r.deps.Wallet.Links(ctx, []int64{uid})
	if err != nil {
		return nil, internalErr()
	}
	if len(links) == 0 || !onrampSameAddress(links[0].Address, address) {
		return nil, tgerr.New(400, "WALLET_ADDRESS_INVALID")
	}
	// The internal wallet holds TON, so the credit asset must be TON. The
	// client's crypto_amount is deliberately ignored: the credit is priced
	// server-side from the amount actually charged.
	if !strings.EqualFold(strings.TrimSpace(req.CryptoCurrency), "TON") {
		return nil, tgerr.New(400, "METHOD_INVALID")
	}
	// The provider must actually advertise TON.
	if _, err := r.deps.Onramp.BaseCurrencies(req.Provider, "TON"); err != nil {
		return nil, tgerr.New(400, "METHOD_INVALID")
	}
	baseCurrencyRaw, _ := req.GetBaseCurrency()
	baseCurrency := strings.ToUpper(strings.TrimSpace(baseCurrencyRaw))
	if baseCurrency == "" {
		return nil, inputRequestInvalidErr()
	}
	baseAmount, _ := req.GetBaseAmount()
	amountMinor, ok := onrampBaseMinorUnits(baseAmount)
	if !ok {
		return nil, inputRequestInvalidErr()
	}
	// The price is scoped to the provider's invoicing currency; a base currency
	// the rate was not priced for is rejected rather than mispriced.
	rate, priceCurrency, ok := r.deps.Onramp.WalletTopupPrice(req.Provider)
	if !ok {
		// No server-side price means we cannot size the credit safely; fail
		// closed rather than open an invoice the wallet can never be credited
		// for.
		return nil, tgerr.New(400, "WALLET_UNAVAILABLE")
	}
	if baseCurrency != priceCurrency {
		return nil, tgerr.New(400, "METHOD_INVALID")
	}
	// Enforce the provider's declared amount limits when it advertises them.
	limits, limited, err := r.deps.Onramp.Limits(req.Provider, "TON", baseCurrency, onrampRequestPaymentMethod(req.GetPaymentMethod()))
	if err != nil {
		return nil, onrampErr(err)
	}
	if limited && !onrampAmountWithinLimits(amountMinor, limits) {
		return nil, inputRequestInvalidErr()
	}
	if r.deps.PaymentProviders == nil || !r.deps.PaymentProviders.Available() {
		return nil, tgerr.New(400, "WALLET_UNAVAILABLE")
	}
	// rate is nanoton per whole base unit; amountMinor is hundredths (the
	// codebase's fixed 2-decimal money convention). The multiply is checked:
	// amountMinor is client-controlled and rate is config, so neither is trusted
	// to fit.
	if rate <= 0 || amountMinor > maxOnrampInt64/rate {
		return nil, inputRequestInvalidErr()
	}
	nanoton := amountMinor * rate / 100
	if nanoton <= 0 {
		return nil, tgerr.New(400, "WALLET_UNAVAILABLE")
	}
	successURL, _ := req.GetSuccessReturnURL()
	res, err := r.deps.PaymentProviders.CreateCheckout(ctx, domain.PaymentCheckoutRequest{
		BuyerUserID: uid, Product: domain.PaymentProductWalletTopup, Provider: req.Provider,
		Currency: baseCurrency, Amount: amountMinor, CryptoAmountNanoton: nanoton,
		Title: "Wallet top-up", Description: "Wallet top-up", ReturnURL: successURL,
	})
	if err != nil {
		return nil, tgerr.New(400, "WALLET_UNAVAILABLE")
	}
	return &tg.OnrampSession{
		Provider:  res.Provider,
		SessionID: res.Token,
		URL:       res.PayURL,
	}, nil
}

// onrampSameAddress compares two TON addresses by canonical form, falling back to
// a trimmed comparison when either is not parseable.
func onrampSameAddress(a, b string) bool {
	pa, errA := ton.ParseAddress(strings.TrimSpace(a))
	pb, errB := ton.ParseAddress(strings.TrimSpace(b))
	if errA == nil && errB == nil {
		return pa.String() == pb.String()
	}
	return strings.TrimSpace(a) == strings.TrimSpace(b)
}

// onrampAmountWithinLimits reports whether amountMinor (hundredths) is within the
// provider's declared decimal min/max, treating an empty bound as open. A bound
// may be zero ("0" bounds nothing), unlike an amount, which must be positive.
func onrampAmountWithinLimits(amountMinor int64, limits domain.OnrampLimits) bool {
	if min := strings.TrimSpace(limits.BaseMinAmount); min != "" {
		if minMinor, ok := onrampDecimalMinorUnits(min); !ok || amountMinor < minMinor {
			return false
		}
	}
	if max := strings.TrimSpace(limits.BaseMaxAmount); max != "" {
		if maxMinor, ok := onrampDecimalMinorUnits(max); !ok || amountMinor > maxMinor {
			return false
		}
	}
	return true
}

// onrampBaseMinorUnits parses a positive decimal fiat amount into minor units
// (hundredths), the form paymentproviders.CreateCheckout expects. A zero amount
// is rejected.
func onrampBaseMinorUnits(amount string) (int64, bool) {
	minor, ok := onrampDecimalMinorUnits(amount)
	if !ok || minor <= 0 {
		return 0, false
	}
	return minor, true
}

// onrampDecimalMinorUnits parses a non-negative decimal fiat amount into minor
// units (hundredths). It is integer parsing, not float, and rejects more than
// two fractional digits rather than silently rounding money.
func onrampDecimalMinorUnits(amount string) (int64, bool) {
	amount = strings.TrimSpace(amount)
	if amount == "" {
		return 0, false
	}
	intPart, fracPart, hasFrac := strings.Cut(amount, ".")
	if intPart == "" {
		intPart = "0"
	}
	if !allDigits(intPart) {
		return 0, false
	}
	if len(fracPart) > 2 {
		return 0, false
	}
	if hasFrac && !allDigits(fracPart) {
		return 0, false
	}
	for len(fracPart) < 2 {
		fracPart += "0"
	}
	whole, err := strconv.ParseInt(intPart, 10, 64)
	if err != nil {
		return 0, false
	}
	frac, err := strconv.ParseInt(fracPart, 10, 64)
	if err != nil {
		return 0, false
	}
	if whole > (1<<62)/100 {
		return 0, false
	}
	return whole*100 + frac, true
}

func allDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}
