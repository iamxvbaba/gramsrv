// Package onramp fronts external fiat/crypto gateways for buying crypto into a
// user's wallet (payments.getOnramp*/createOnrampSession).
//
// The on-ramp surface is gateway metadata plus the server-side TON price used to
// size a wallet top-up. It never opens an invoice or credits a wallet itself:
// the RPC layer opens a wallet_topup payment intent through the payment-provider
// stack, and the payment reconciler credits the wallet once the gateway
// confirms. That way the credited amount is derived from what the gateway
// actually charged, not from a client-supplied crypto amount.
package onramp

import (
	"errors"
	"strings"
	"time"

	"telesrv/internal/domain"
)

var (
	// ErrOnrampUnavailable reports that no gateway is configured.
	ErrOnrampUnavailable = errors.New("onramp unavailable")
	// ErrOnrampInvalid reports a malformed request or unknown provider.
	ErrOnrampInvalid = errors.New("onramp request invalid")
)

// Provider is one configured on-ramp provider.
type Provider struct {
	ID   string
	Name string
	// Currency is the ISO-4217 base currency the gateway invoices in.
	Currency string
	// Crypto are the crypto assets the provider can deliver (e.g. TON, USDT).
	Crypto []string
	// Base are the accepted fiat base currencies; empty derives [Currency].
	Base []string
	// MinAmount / MaxAmount are base-currency decimal strings ("" = unbounded).
	MinAmount string
	MaxAmount string
	// Methods are the payment methods (card, sbp, ...); empty derives ["card"].
	Methods []string
	// CallbackURL is the gateway webhook the operator configured.
	CallbackURL string
	// Token is the per-provider secret passed through to the gateway.
	Token string
	// NanotonPerUnit is the nanoton credited per whole base-currency unit for a
	// wallet top-up. It is the server-side price that sizes the credit: zero
	// means the provider cannot size a top-up, so createOnrampSession fails
	// closed rather than trusting a client-supplied crypto amount.
	NanotonPerUnit int64
}

// Option customizes a Service.
type Option func(*Service)

// WithClock overrides the time source (tests).
func WithClock(now func() time.Time) Option {
	return func(s *Service) {
		if now != nil {
			s.now = now
		}
	}
}

// Service answers the on-ramp RPC family from the configured providers.
type Service struct {
	providers []Provider
	now       func() time.Time
}

// New builds a service from the configured providers.
func New(providers []Provider, opts ...Option) *Service {
	s := &Service{providers: append([]Provider(nil), providers...), now: time.Now}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Available reports whether any provider is configured.
func (s *Service) Available() bool {
	return s != nil && len(s.providers) > 0
}

func (s *Service) provider(id string) (Provider, bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	for _, p := range s.providers {
		if strings.EqualFold(p.ID, id) {
			return p, true
		}
	}
	return Provider{}, false
}

func providerBase(p Provider) []string {
	if len(p.Base) > 0 {
		return p.Base
	}
	if strings.TrimSpace(p.Currency) != "" {
		return []string{strings.ToUpper(p.Currency)}
	}
	return nil
}

func providerMethods(p Provider) []string {
	if len(p.Methods) > 0 {
		return p.Methods
	}
	return []string{"card"}
}

// Providers lists every configured provider.
func (s *Service) Providers() []domain.OnrampProvider {
	if s == nil {
		return nil
	}
	out := make([]domain.OnrampProvider, 0, len(s.providers))
	for _, p := range s.providers {
		out = append(out, domain.OnrampProvider{
			ID:                     p.ID,
			Name:                   p.Name,
			Crypto:                 append([]string(nil), p.Crypto...),
			Base:                   append([]string(nil), providerBase(p)...),
			SupportsBaseCurrencies: len(providerBase(p)) > 0,
			SupportsLimits:         p.MinAmount != "" || p.MaxAmount != "",
		})
	}
	return out
}

// Availability answers getOnrampAvailability.
func (s *Service) Availability() domain.OnrampAvailability {
	if !s.Available() {
		return domain.OnrampAvailability{Allowed: false, BuyAllowed: false}
	}
	methods := []domain.OnrampMethodAvailability{}
	seen := map[string]struct{}{}
	for _, p := range s.providers {
		for _, method := range providerMethods(p) {
			if _, ok := seen[method]; ok {
				continue
			}
			seen[method] = struct{}{}
			methods = append(methods, domain.OnrampMethodAvailability{Available: true, PaymentMethod: method})
		}
	}
	return domain.OnrampAvailability{Allowed: true, BuyAllowed: true, Methods: methods}
}

// BaseCurrencies answers getOnrampBaseCurrencies.
func (s *Service) BaseCurrencies(provider, cryptoCurrency string) ([]string, error) {
	if s == nil || !s.Available() {
		return nil, ErrOnrampUnavailable
	}
	p, ok := s.provider(provider)
	if !ok {
		return nil, ErrOnrampInvalid
	}
	if currency := strings.TrimSpace(cryptoCurrency); currency != "" && !containsFold(p.Crypto, currency) {
		return nil, ErrOnrampInvalid
	}
	return providerBase(p), nil
}

// Limits answers getOnrampLimits. supported=false means the provider did not
// declare limits (its capability flag is false).
func (s *Service) Limits(provider, cryptoCurrency, baseCurrency, paymentMethod string) (domain.OnrampLimits, bool, error) {
	if s == nil || !s.Available() {
		return domain.OnrampLimits{}, false, ErrOnrampUnavailable
	}
	p, ok := s.provider(provider)
	if !ok {
		return domain.OnrampLimits{}, false, ErrOnrampInvalid
	}
	base := strings.ToUpper(strings.TrimSpace(baseCurrency))
	if base == "" && len(providerBase(p)) > 0 {
		base = providerBase(p)[0]
	}
	if base != "" && !containsFold(providerBase(p), base) {
		return domain.OnrampLimits{}, false, ErrOnrampInvalid
	}
	if p.MinAmount == "" && p.MaxAmount == "" {
		return domain.OnrampLimits{}, false, nil
	}
	return domain.OnrampLimits{
		Provider: p.ID, BaseCurrency: base, BaseMinAmount: p.MinAmount, BaseMaxAmount: p.MaxAmount,
		CryptoCurrency: strings.ToUpper(strings.TrimSpace(cryptoCurrency)), PaymentMethod: strings.TrimSpace(paymentMethod),
	}, true, nil
}

// Quote answers getOnrampQuote when the provider prices before session creation.
// Gateways that quote only at creation return supported=false.
func (s *Service) Quote(req domain.OnrampQuoteRequest) (domain.OnrampQuote, bool, error) {
	if s == nil || !s.Available() {
		return domain.OnrampQuote{}, false, ErrOnrampUnavailable
	}
	if _, ok := s.provider(req.Provider); !ok {
		return domain.OnrampQuote{}, false, ErrOnrampInvalid
	}
	// A rate source is deployment-specific; the generic seam cannot quote yet,
	// so getOnrampQuote always answers METHOD_INVALID (supported=false) and the
	// provider advertises no quote capability.
	return domain.OnrampQuote{}, false, nil
}

// WalletTopupPrice returns the nanoton-per-whole-unit rate and the base currency
// it is priced in for a wallet top-up through provider. ok=false when the
// provider is unknown or has no rate configured, so the caller fails closed
// instead of trusting a client-supplied crypto amount. The currency is returned
// so the caller can reject a base currency the rate was not priced for.
func (s *Service) WalletTopupPrice(provider string) (rate int64, currency string, ok bool) {
	if s == nil || !s.Available() {
		return 0, "", false
	}
	p, ok := s.provider(provider)
	if !ok || p.NanotonPerUnit <= 0 {
		return 0, "", false
	}
	currency = strings.ToUpper(strings.TrimSpace(p.Currency))
	if currency == "" {
		return 0, "", false
	}
	return p.NanotonPerUnit, currency, true
}

func containsFold(list []string, want string) bool {
	for _, item := range list {
		if strings.EqualFold(strings.TrimSpace(item), want) {
			return true
		}
	}
	return false
}
