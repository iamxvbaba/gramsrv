// Package onramp fronts external fiat/crypto gateways for buying crypto into a
// user's wallet (payments.getOnramp*/createOnrampSession).
//
// A Gateway is one rail; the server already has many for Stars/Premium
// purchases (internal/app/paymentproviders), and their Provider.Create maps onto
// this Gateway seam. This package owns only the on-ramp metadata and the session
// creation; it never credits a wallet itself — the gateway's verified callback
// does that through the wallet layer.
package onramp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"telesrv/internal/domain"
)

var (
	// ErrOnrampUnavailable reports that no gateway is configured.
	ErrOnrampUnavailable = errors.New("onramp unavailable")
	// ErrOnrampInvalid reports a malformed request or unknown provider.
	ErrOnrampInvalid = errors.New("onramp request invalid")
	// ErrOnrampUnsupported reports a method the selected provider does not
	// support (the matching capability flag is false).
	ErrOnrampUnsupported = errors.New("onramp capability unsupported")
)

// ChargeRequest is the provider-agnostic invoice request handed to a Gateway.
// It mirrors paymentproviders.ChargeRequest so an adapter is trivial.
type ChargeRequest struct {
	Token       string
	OrderID     string
	Amount      string
	Currency    string
	Description string
	ReturnURL   string
	CallbackURL string
	BuyerUserID int64
	BuyerEmail  string
}

// Charge is a created gateway invoice.
type Charge struct {
	ProviderPaymentID string
	PayURL            string
	ExpiresAt         int
}

// Gateway is one on-ramp rail.
type Gateway interface {
	Create(ctx context.Context, req ChargeRequest) (Charge, error)
}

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
	// SupportsQuote is false for gateways that price only at session creation.
	SupportsQuote bool
	// Gateway performs the actual invoice creation.
	Gateway Gateway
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

// Creditor credits a settled top-up into the user's wallet. The gateway's
// verified callback (or its reconciler) calls Service.Settle; the wallet layer
// owns the actual credit.
type Creditor interface {
	CreditWallet(ctx context.Context, userID, amountNanoton int64, date int) (int64, error)
}

// WithCreditor attaches the wallet-credit seam so settled top-ups can be paid out.
func WithCreditor(c Creditor) Option {
	return func(s *Service) {
		if c != nil {
			s.creditor = c
		}
	}
}

// SettleRequest is a verified gateway payment to credit.
type SettleRequest struct {
	Provider          string
	ProviderPaymentID string
	UserID            int64
	AmountNanoton     int64
	Date              int
}

// SettleResult carries the credited wallet balance.
type SettleResult struct {
	Balance int64
}

// Settle credits a verified gateway payment into the user's wallet. It is the
// seam the payment reconciler calls once per gateway payment; the reconciler
// owns idempotency.
func (s *Service) Settle(ctx context.Context, req SettleRequest) (SettleResult, error) {
	if s == nil || s.creditor == nil {
		return SettleResult{}, ErrOnrampUnavailable
	}
	if req.UserID <= 0 || req.AmountNanoton <= 0 || req.Date <= 0 {
		return SettleResult{}, ErrOnrampInvalid
	}
	balance, err := s.creditor.CreditWallet(ctx, req.UserID, req.AmountNanoton, req.Date)
	if err != nil {
		return SettleResult{}, err
	}
	return SettleResult{Balance: balance}, nil
}

// Service answers the on-ramp RPC family from the configured providers.
type Service struct {
	providers []Provider
	creditor  Creditor
	now       func() time.Time
}

// New builds a service from the configured providers. A provider without a
// Gateway is still listed but cannot create sessions.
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
			SupportsQuote:          p.SupportsQuote,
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
	p, ok := s.provider(req.Provider)
	if !ok {
		return domain.OnrampQuote{}, false, ErrOnrampInvalid
	}
	if !p.SupportsQuote {
		return domain.OnrampQuote{}, false, nil
	}
	// A rate source is deployment-specific; providers that support quote expose
	// it through their own API, which this generic seam does not model yet.
	return domain.OnrampQuote{}, false, nil
}

// CreateSession answers createOnrampSession by opening a gateway invoice.
func (s *Service) CreateSession(ctx context.Context, req domain.OnrampSessionRequest) (domain.OnrampSession, error) {
	if s == nil || !s.Available() {
		return domain.OnrampSession{}, ErrOnrampUnavailable
	}
	p, ok := s.provider(req.Provider)
	if !ok {
		return domain.OnrampSession{}, ErrOnrampInvalid
	}
	if p.Gateway == nil {
		return domain.OnrampSession{}, ErrOnrampUnavailable
	}
	address := strings.TrimSpace(req.Address)
	if address == "" || req.UserID <= 0 {
		return domain.OnrampSession{}, ErrOnrampInvalid
	}
	amount := strings.TrimSpace(req.BaseAmount)
	if amount == "" {
		amount = strings.TrimSpace(req.CryptoAmount)
	}
	if amount == "" {
		return domain.OnrampSession{}, ErrOnrampInvalid
	}
	currency := p.Currency
	if base := strings.ToUpper(strings.TrimSpace(req.BaseCurrency)); base != "" {
		currency = base
	}
	now := s.now()
	charge, err := p.Gateway.Create(ctx, ChargeRequest{
		Token:       p.Token,
		OrderID:     fmt.Sprintf("onramp:%d:%d", req.UserID, now.UnixNano()),
		Amount:      amount,
		Currency:    currency,
		Description: "Wallet top-up",
		ReturnURL:   req.SuccessURL,
		CallbackURL: p.CallbackURL,
		BuyerUserID: req.UserID,
	})
	if err != nil {
		return domain.OnrampSession{}, err
	}
	return domain.OnrampSession{
		Provider:    p.ID,
		SessionID:   charge.ProviderPaymentID,
		URL:         charge.PayURL,
		ExpiresDate: charge.ExpiresAt,
	}, nil
}

func containsFold(list []string, want string) bool {
	for _, item := range list {
		if strings.EqualFold(strings.TrimSpace(item), want) {
			return true
		}
	}
	return false
}
