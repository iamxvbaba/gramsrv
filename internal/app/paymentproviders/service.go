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
	"golang.org/x/time/rate"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

var (
	// ErrNoProvider is returned when no payment provider is configured.
	ErrNoProvider = errors.New("paymentproviders: no provider configured")
	// ErrUnknownProvider is returned for a callback addressed to an unknown id.
	ErrUnknownProvider = domain.ErrPaymentUnknownProvider
	// ErrRateLimited is returned when the webhook endpoint is over its budget.
	ErrRateLimited = domain.ErrPaymentRateLimited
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
	// USDToRUB, USDToEUR and USDToCNY convert the USD catalog for gateways that
	// invoice in a different currency than the client displayed. A rate of zero
	// means that currency cannot be reached from USD.
	USDToRUB  float64
	USDToEUR  float64
	USDToCNY  float64
	IntentTTL time.Duration
	// SettleMaxAttempts is how many reconciler failures an intent may collect
	// before it is flagged for attention and dropped from the sweep.
	SettleMaxAttempts int
	// Retention is how long a settled/expired/failed intent is kept.
	Retention time.Duration
	// WebhookRate/WebhookBurst bound the public webhook throughput; zero uses
	// the defaults.
	WebhookRate  float64
	WebhookBurst int
	Now          func() time.Time
	Logger       *zap.Logger
}

// Service is the provider business layer: it opens checkouts, reads intents
// back for settlement, and confirms signed callbacks.
type Service struct {
	store             store.PaymentIntentStore
	registry          *Registry
	settler           Settler
	publicBaseURL     string
	topupTiers        []domain.StarsTopupTier
	usdToRUB          float64
	usdToEUR          float64
	usdToCNY          float64
	intentTTL         time.Duration
	settleMaxAttempts int
	retention         time.Duration
	limiter           *rate.Limiter
	now               func() time.Time
	logger            *zap.Logger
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
	attempts := cfg.SettleMaxAttempts
	if attempts <= 0 {
		attempts = 5
	}
	retention := cfg.Retention
	if retention <= 0 {
		retention = 30 * 24 * time.Hour
	}
	ratePerSecond := cfg.WebhookRate
	if ratePerSecond <= 0 {
		ratePerSecond = 100
	}
	burst := cfg.WebhookBurst
	if burst <= 0 {
		burst = 200
	}
	return &Service{
		store:             cfg.IntentStore,
		registry:          cfg.Registry,
		settler:           cfg.Settler,
		publicBaseURL:     strings.TrimRight(cfg.PublicBaseURL, "/"),
		topupTiers:        cfg.TopupTiers,
		usdToRUB:          cfg.USDToRUB,
		usdToEUR:          cfg.USDToEUR,
		usdToCNY:          cfg.USDToCNY,
		intentTTL:         ttl,
		settleMaxAttempts: attempts,
		retention:         retention,
		limiter:           rate.NewLimiter(rate.Limit(ratePerSecond), burst),
		now:               now,
		logger:            logger,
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

// providerForCurrency returns the gateway that invoices in currency, falling
// back to the preferred gateway.
func (s *Service) providerForCurrency(currency string) (Provider, bool) {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if currency != "" {
		for _, p := range s.registry.All() {
			if strings.EqualFold(p.Currency(), currency) {
				return p, true
			}
		}
	}
	return s.registry.First()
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
		minor, ok := convertMinorUnits(tier.Currency, tier.Amount, currency, s.usdToRUB, s.usdToEUR, s.usdToCNY)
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
	// Pin the gateway when the caller names one (on-ramp); otherwise pick the
	// gateway that already invoices in the requested currency so a USD-priced
	// form is not converted when a USD gateway exists.
	var (
		p  Provider
		ok bool
	)
	if id := strings.TrimSpace(req.Provider); id != "" {
		p, ok = s.registry.ByID(id)
	} else {
		p, ok = s.providerForCurrency(req.Currency)
	}
	if !ok {
		return domain.PaymentCheckoutResult{}, ErrNoProvider
	}
	chargeMinor, ok := convertMinorUnits(req.Currency, req.Amount, p.Currency(), s.usdToRUB, s.usdToEUR, s.usdToCNY)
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
		CryptoAmountNanoton: req.CryptoAmountNanoton,
		Status:              domain.PaymentIntentPending, CreatedAt: now, ExpiresAt: now + int(s.intentTTL.Seconds()),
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
	if err := s.store.AttachPaymentIntentProvider(ctx, token, p.ID(), charge.ProviderPaymentID, charge.PayURL, charge.QRPayload, charge.ExpiresAt); err != nil {
		return domain.PaymentCheckoutResult{}, fmt.Errorf("paymentproviders: attach provider: %w", err)
	}
	// A QR-only gateway (WeChat Native, Alipay precreate) has no hosted page, so
	// the client is sent to our checkout page, which renders the QR payload.
	resultURL := strings.TrimSpace(charge.PayURL)
	if resultURL == "" && strings.TrimSpace(charge.QRPayload) != "" {
		resultURL = s.checkoutURL(token)
	}
	return domain.PaymentCheckoutResult{Token: token, Provider: p.ID(), PayURL: resultURL}, nil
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
	if s.limiter != nil && !s.limiter.Allow() {
		return ErrRateLimited
	}
	p, ok := s.registry.ByID(providerID)
	if !ok {
		return ErrUnknownProvider
	}
	var callbacks []Callback
	if batch, ok := p.(BatchCallbackProvider); ok {
		verified, err := batch.VerifyCallbacks(header, body)
		if err != nil {
			return err
		}
		callbacks = verified
	} else {
		cb, err := p.VerifyCallback(header, body)
		if err != nil {
			return err
		}
		callbacks = []Callback{cb}
	}
	for _, cb := range callbacks {
		if err := s.confirmCallback(ctx, providerID, p, cb); err != nil {
			return err
		}
	}
	return nil
}

// confirmCallback settles one verified provider notification. Non-paid or
// unknown invoices are accepted as no-ops.
func (s *Service) confirmCallback(ctx context.Context, providerID string, p Provider, cb Callback) error {
	if !cb.Paid || cb.ProviderPaymentID == "" {
		return nil
	}
	// Resolve the intent before any outbound call: an unknown invoice is a
	// no-op, so an unsigned callback cannot make the server call the gateway
	// for an id it does not own.
	intent, found, err := s.store.PaymentIntentByProvider(ctx, providerID, cb.ProviderPaymentID)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	// Providers whose callback is unsigned (or only a trigger) must have the
	// paid state re-read from the gateway, so a forged callback cannot mark an
	// intent paid.
	if checker, ok := p.(StatusChecker); ok {
		verified, err := checker.Check(ctx, cb.ProviderPaymentID)
		if err != nil {
			// Re-reading the gateway is a server-side step: a failure here means
			// the gateway (or the operator's Nano node) could not be read, not
			// that the callback is malformed. Mark it retryable so the web layer
			// answers 503, not 400, and a sender that retries can still settle it.
			return fmt.Errorf("paymentproviders: verify callback: %w",
				errors.Join(err, domain.ErrPaymentUnavailable))
		}
		if !verified.Paid {
			return nil
		}
		if verified.ProviderPaymentID == "" || verified.ProviderPaymentID != cb.ProviderPaymentID {
			return fmt.Errorf("paymentproviders: verify callback payment id mismatch: got %q want %q",
				verified.ProviderPaymentID, cb.ProviderPaymentID)
		}
		if verified.Amount == "" {
			verified.Amount = cb.Amount
		}
		if verified.Currency == "" {
			verified.Currency = cb.Currency
		}
		cb = verified
	}
	if !callbackCoversIntent(intent, cb) {
		return fmt.Errorf("paymentproviders: callback amount %s %s does not cover intent %s %s",
			cb.Amount, cb.Currency, intent.ChargeAmount, intent.ChargeCurrency)
	}
	paidAt := cb.PaidAt
	if paidAt == 0 {
		paidAt = int(s.now().Unix())
	}
	_, _, err = s.store.MarkPaymentIntentPaid(ctx, providerID, cb.ProviderPaymentID, paidAt)
	return err
}

// WebhookAckBody returns the response body the provider requires for an
// accepted webhook, defaulting to "ok" for providers without an explicit ack.
func (s *Service) WebhookAckBody(providerID string) string {
	if s == nil || s.registry == nil {
		return "ok"
	}
	if p, ok := s.registry.ByID(providerID); ok {
		if ack, ok := p.(CallbackAckProvider); ok {
			if body := ack.CallbackAckBody(); body != "" {
				return body
			}
		}
	}
	return "ok"
}

// callbackCoversIntent reports whether the gateway-reported amount settles the
// intent. When the gateway does not report an amount, or the currency differs
// from the invoiced one (so the two are not comparable), the check is skipped
// because the gateway itself enforced the invoice amount.
func callbackCoversIntent(intent domain.PaymentIntent, cb Callback) bool {
	if strings.TrimSpace(cb.Amount) == "" || strings.TrimSpace(cb.Currency) == "" {
		return true
	}
	if normalizeCurrency(cb.Currency) != normalizeCurrency(intent.ChargeCurrency) {
		return true
	}
	paidMinor, ok := parseMinor(cb.Amount)
	if !ok {
		return true
	}
	chargedMinor, ok := parseMinor(intent.ChargeAmount)
	if !ok {
		return true
	}
	return paidMinor >= chargedMinor
}

// normalizeCurrency uppercases a currency and maps the ISO 4217 numeric code to
// its alpha code, so a gateway that reports "643" still compares equal to "RUB".
func normalizeCurrency(currency string) string {
	switch strings.ToUpper(strings.TrimSpace(currency)) {
	case "643":
		return "RUB"
	case "840":
		return "USD"
	case "978":
		return "EUR"
	case "826":
		return "GBP"
	default:
		return strings.ToUpper(strings.TrimSpace(currency))
	}
}

// Retry clears a paid intent's needs_attention flag and attempt counter so it
// re-enters the reconciler sweep. It returns whether the flag was set.
func (s *Service) Retry(ctx context.Context, token string) (bool, error) {
	if s == nil || s.store == nil {
		return false, nil
	}
	return s.store.ResetPaymentIntentAttention(ctx, token)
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
	now := int(s.now().Unix())
	// Housekeeping first: expire abandoned checkouts and prune old terminal rows
	// so the queue does not grow without bound.
	if _, err := s.store.ExpirePendingPaymentIntents(ctx, now, 500); err != nil {
		s.logger.Warn("expire payment intents failed", zap.Error(err))
	}
	if _, err := s.store.DeleteTerminalPaymentIntents(ctx, now-int(s.retention.Seconds()), 500); err != nil {
		s.logger.Warn("prune payment intents failed", zap.Error(err))
	}
	intents, err := s.store.PaidUnsettledPaymentIntents(ctx, 100)
	if err != nil {
		return 0, err
	}
	settled := 0
	for _, intent := range intents {
		if err := s.settler.SettlePaidIntent(ctx, intent); err != nil {
			// Count the failure; once it reaches the limit the intent leaves the
			// queue with needs_attention so it cannot block newer paid intents.
			if recordErr := s.store.RecordPaymentIntentSettleFailure(ctx, intent.Token, s.settleMaxAttempts); recordErr != nil {
				s.logger.Warn("record settle failure failed", zap.String("token", intent.Token), zap.Error(recordErr))
			}
			attention := intent.SettleAttempts+1 >= s.settleMaxAttempts
			s.logger.Warn("reconcile payment intent failed",
				zap.String("token", intent.Token), zap.String("provider", intent.Provider),
				zap.Int("attempts", intent.SettleAttempts+1), zap.Bool("needs_attention", attention), zap.Error(err))
			continue
		}
		if err := s.store.MarkPaymentIntentSettled(ctx, intent.Token, now); err != nil {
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
// another's, pivoting through USD with the operator-set rates. USD, RUB, EUR and
// CNY all use 2 minor digits, so the ratios apply directly; a future zero-decimal
// currency (JPY, KRW) would need a minor-unit-aware path here. A rate of zero
// means the currency cannot be priced and the conversion fails.
func convertMinorUnits(from string, minor int64, to string, usdToRUB, usdToEUR, usdToCNY float64) (int64, bool) {
	from = strings.ToUpper(strings.TrimSpace(from))
	to = strings.ToUpper(strings.TrimSpace(to))
	if from == to {
		return minor, true
	}
	// usdPerUnit is how many USD one major unit of cur is worth.
	usdPerUnit := func(cur string) (float64, bool) {
		switch cur {
		case "USD":
			return 1, true
		case "RUB":
			if usdToRUB > 0 {
				return 1 / usdToRUB, true
			}
		case "EUR":
			if usdToEUR > 0 {
				return 1 / usdToEUR, true
			}
		case "CNY":
			if usdToCNY > 0 {
				return 1 / usdToCNY, true
			}
		}
		return 0, false
	}
	rateFrom, ok := usdPerUnit(from)
	if !ok {
		return 0, false
	}
	rateTo, ok := usdPerUnit(to)
	if !ok {
		return 0, false
	}
	usdMinor := float64(minor) * rateFrom
	return int64(math.Round(usdMinor / rateTo)), true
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
