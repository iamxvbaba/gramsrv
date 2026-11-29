package paymentproviders

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

var (
	// ErrNoProvider is returned when no payment provider is configured.
	ErrNoProvider = errors.New("paymentproviders: no provider configured")
	// ErrUnknownProvider is returned for a callback addressed to an unknown id.
	ErrUnknownProvider = errors.New("paymentproviders: unknown provider")
)

// Settler finalizes a paid intent with no client session, so a checkout whose
// buyer never returned to the app still credits them. Implementations drive the
// existing idempotent Stars/Premium settlement from the persisted form.
type Settler interface {
	SettlePaidIntent(ctx context.Context, intent domain.PaymentIntent) error
}

// Config wires one Service instance.
type Config struct {
	// IntentStore persists checkout intents; tests inject a memory store.
	IntentStore   store.PaymentIntentStore
	Registry      *Registry
	Settler       Settler
	PublicBaseURL string
	// TopupTiers is the base Stars catalog in USD minor units. TopupOptions
	// converts it to the active provider's currency.
	TopupTiers []domain.StarsTopupTier
	// USDToRUB converts between USD and RUB for gateways that invoice in a
	// different currency than the client displayed.
	USDToRUB  float64
	IntentTTL time.Duration
	Now       func() time.Time
	Logger    *zap.Logger
}

// Service is the provider business layer: it opens checkouts, reads intents
// back for settlement, and confirms signed callbacks.
type Service struct {
	store         store.PaymentIntentStore
	registry      *Registry
	settler       Settler
	publicBaseURL string
	topupTiers    []domain.StarsTopupTier
	usdToRUB      float64
	intentTTL     time.Duration
	now           func() time.Time
	logger        *zap.Logger
}

// NewService builds a Service. A nil logger becomes a no-op.
func NewService(cfg Config) *Service {
	logger := cfg.Logger
	if logger == nil {
		logger = zap.NewNop()
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	ttl := cfg.IntentTTL
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	return &Service{
		store:         cfg.IntentStore,
		registry:      cfg.Registry,
		settler:       cfg.Settler,
		publicBaseURL: strings.TrimRight(cfg.PublicBaseURL, "/"),
		topupTiers:    cfg.TopupTiers,
		usdToRUB:      cfg.USDToRUB,
		intentTTL:     ttl,
		now:           now,
		logger:        logger,
	}
}

// Available reports whether at least one provider is configured.
func (s *Service) Available() bool { return s != nil && !s.registry.Empty() }

// ProviderIDs returns the configured provider ids in preference order.
func (s *Service) ProviderIDs() []string {
	if s == nil {
		return nil
	}
	return s.registry.IDs()
}

// TopupOptions returns the Stars catalog in the active provider's currency.
// When no provider is configured it returns nil and the RPC layer falls back
// to the dev catalog.
func (s *Service) TopupOptions() []domain.StarsTopupTier {
	if !s.Available() {
		return nil
	}
	p, _ := s.registry.First()
	currency := p.Currency()
	out := make([]domain.StarsTopupTier, 0, len(s.topupTiers))
	for _, tier := range s.topupTiers {
		minor, ok := convertMinorUnits(tier.Currency, tier.Amount, currency, s.usdToRUB)
		if !ok || minor <= 0 {
			continue
		}
		out = append(out, domain.StarsTopupTier{Stars: tier.Stars, Currency: currency, Amount: minor})
	}
	return out
}

// CreateCheckout opens a provider invoice for an already-issued form and
// persists the pending intent.
func (s *Service) CreateCheckout(ctx context.Context, req domain.PaymentCheckoutRequest) (domain.PaymentCheckoutResult, error) {
	if !s.Available() {
		return domain.PaymentCheckoutResult{}, ErrNoProvider
	}
	p, _ := s.registry.First()
	chargeMinor, ok := convertMinorUnits(req.Currency, req.Amount, p.Currency(), s.usdToRUB)
	if !ok || chargeMinor <= 0 {
		return domain.PaymentCheckoutResult{}, fmt.Errorf("paymentproviders: unsupported conversion %s->%s", req.Currency, p.Currency())
	}
	token, err := newCheckoutToken()
	if err != nil {
		return domain.PaymentCheckoutResult{}, err
	}
	now := int(s.now().Unix())
	intent := domain.PaymentIntent{
		Token: token, FormID: req.FormID, BuyerUserID: req.BuyerUserID, Product: req.Product,
		Provider: p.ID(), DisplayCurrency: req.Currency, DisplayAmount: req.Amount,
		ChargeCurrency: p.Currency(), ChargeAmount: formatMinor(p.Currency(), chargeMinor),
		Status: domain.PaymentIntentPending, CreatedAt: now, ExpiresAt: now + int(s.intentTTL.Seconds()),
	}
	if _, err := s.store.CreatePaymentIntent(ctx, intent); err != nil {
		return domain.PaymentCheckoutResult{}, fmt.Errorf("paymentproviders: persist intent: %w", err)
	}
	returnURL := strings.TrimSpace(req.ReturnURL)
	if returnURL == "" {
		returnURL = s.checkoutURL(token)
	}
	charge, err := p.Create(ctx, ChargeRequest{
		Token: token, OrderID: token, Amount: intent.ChargeAmount, Currency: p.Currency(),
		Description: req.Description, ReturnURL: returnURL, CallbackURL: s.webhookURL(p.ID()),
		BuyerUserID: req.BuyerUserID,
	})
	if err != nil {
		_ = s.store.MarkPaymentIntentStatus(ctx, token, domain.PaymentIntentFailed)
		return domain.PaymentCheckoutResult{}, fmt.Errorf("paymentproviders: create charge: %w", err)
	}
	if err := s.store.AttachPaymentIntentProvider(ctx, token, p.ID(), charge.ProviderPaymentID, charge.PayURL); err != nil {
		return domain.PaymentCheckoutResult{}, fmt.Errorf("paymentproviders: attach provider: %w", err)
	}
	return domain.PaymentCheckoutResult{Token: token, Provider: p.ID(), PayURL: charge.PayURL}, nil
}

// PaymentIntentByToken reads one intent for the checkout page and settlement.
func (s *Service) PaymentIntentByToken(ctx context.Context, token string) (domain.PaymentIntent, bool, error) {
	if s == nil || s.store == nil || token == "" {
		return domain.PaymentIntent{}, false, nil
	}
	return s.store.PaymentIntentByToken(ctx, token)
}

// ConfirmWebhook verifies a provider callback and flips the matching intent to
// paid. Unknown invoices and non-paid callbacks are accepted as no-ops so a
// gateway is never retried against a 4xx.
func (s *Service) ConfirmWebhook(ctx context.Context, providerID string, header http.Header, body []byte) error {
	p, ok := s.registry.ByID(providerID)
	if !ok {
		return ErrUnknownProvider
	}
	cb, err := p.VerifyCallback(header, body)
	if err != nil {
		return err
	}
	if !cb.Paid || cb.ProviderPaymentID == "" {
		return nil
	}
	// Providers whose callback is unsigned (or only a trigger) must have the
	// paid state re-read from the gateway, so a forged callback cannot mark an
	// intent paid.
	if checker, ok := p.(StatusChecker); ok {
		verified, err := checker.Check(ctx, cb.ProviderPaymentID)
		if err != nil {
			return fmt.Errorf("paymentproviders: verify callback: %w", err)
		}
		if !verified.Paid {
			return nil
		}
		cb = verified
	}
	paidAt := cb.PaidAt
	if paidAt == 0 {
		paidAt = int(s.now().Unix())
	}
	_, _, err = s.store.MarkPaymentIntentPaid(ctx, providerID, cb.ProviderPaymentID, paidAt)
	return err
}

// SetSettler attaches the reconciler's settlement backend after construction.
func (s *Service) SetSettler(settler Settler) {
	if s != nil {
		s.settler = settler
	}
}

// Providers returns the configured provider summaries for the admin panel.
func (s *Service) Providers() []domain.PaymentProviderInfo {
	if s == nil {
		return nil
	}
	out := make([]domain.PaymentProviderInfo, 0, len(s.registry.All()))
	for _, p := range s.registry.All() {
		out = append(out, domain.PaymentProviderInfo{
			ID: p.ID(), DisplayName: p.DisplayName(), Kind: string(p.Kind()), Currency: p.Currency(),
		})
	}
	return out
}

// PaymentIntents lists recent intents for the admin panel.
func (s *Service) PaymentIntents(ctx context.Context, limit int) ([]domain.PaymentIntent, error) {
	if s == nil || s.store == nil {
		return nil, nil
	}
	return s.store.ListPaymentIntents(ctx, limit)
}

// ReconcileOnce settles every paid-but-unsettled intent, returning how many it
// finalized. A settlement error leaves the intent unsettled for the next pass.
func (s *Service) ReconcileOnce(ctx context.Context) (int, error) {
	if s == nil || s.store == nil || s.settler == nil {
		return 0, nil
	}
	intents, err := s.store.PaidUnsettledPaymentIntents(ctx, 100)
	if err != nil {
		return 0, err
	}
	settled := 0
	for _, intent := range intents {
		if err := s.settler.SettlePaidIntent(ctx, intent); err != nil {
			s.logger.Warn("reconcile payment intent failed",
				zap.String("token", intent.Token), zap.String("provider", intent.Provider), zap.Error(err))
			continue
		}
		if err := s.store.MarkPaymentIntentSettled(ctx, intent.Token, int(s.now().Unix())); err != nil {
			s.logger.Warn("mark payment intent settled failed", zap.String("token", intent.Token), zap.Error(err))
			continue
		}
		settled++
	}
	return settled, nil
}

// RunReconciler periodically settles paid-but-unsettled intents until ctx is
// done. interval<=0 disables it.
func (s *Service) RunReconciler(ctx context.Context, interval time.Duration) {
	if s == nil || interval <= 0 {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := s.ReconcileOnce(ctx); err != nil {
				s.logger.Warn("payment reconciler pass failed", zap.Error(err))
			}
		}
	}
}

func (s *Service) webhookURL(providerID string) string {
	if s.publicBaseURL == "" {
		return ""
	}
	return s.publicBaseURL + "/payments/webhook/" + providerID
}

func (s *Service) checkoutURL(token string) string {
	if s.publicBaseURL == "" {
		return ""
	}
	return s.publicBaseURL + "/payments/checkout?token=" + token
}

// convertMinorUnits converts an amount in one currency's minor unit to
// another's. Only USD<->RUB is supported, using the operator-set rate; both
// currencies use 2 minor digits so the ratio applies directly.
func convertMinorUnits(from string, minor int64, to string, usdToRUB float64) (int64, bool) {
	from = strings.ToUpper(strings.TrimSpace(from))
	to = strings.ToUpper(strings.TrimSpace(to))
	switch {
	case from == to:
		return minor, true
	case from == "USD" && to == "RUB" && usdToRUB > 0:
		return int64(math.Round(float64(minor) * usdToRUB)), true
	case from == "RUB" && to == "USD" && usdToRUB > 0:
		return int64(math.Round(float64(minor) / usdToRUB)), true
	default:
		return 0, false
	}
}

// formatMinor renders an integer minor-unit amount as a 2-decimal string
// (e.g. 1234 cents -> "12.34"), which is the decimal form the gateways expect.
func formatMinor(_ string, minor int64) string {
	return strconv.FormatFloat(float64(minor)/100, 'f', 2, 64)
}

// parseMinor parses a 2-decimal string back into minor units.
func parseMinor(value string) (int64, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return 0, false
	}
	return int64(math.Round(f * 100)), true
}

func newCheckoutToken() (string, error) {
	var buf [24]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("paymentproviders: token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf[:]), nil
}
