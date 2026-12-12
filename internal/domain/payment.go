package domain

import "errors"

// Payment-layer sentinel errors, shared so the web layer can map a callback
// result to the right HTTP status without importing the provider package.
var (
	// ErrPaymentUnknownProvider marks a callback addressed to an unknown id.
	ErrPaymentUnknownProvider = errors.New("payment: unknown provider")
	// ErrPaymentRateLimited marks a webhook rejected by the rate limiter.
	ErrPaymentRateLimited = errors.New("payment: webhook rate limited")
	// ErrPaymentUnavailable marks a webhook the server could not verify because
	// a provider gateway (or the operator's Nano node) could not be read. The
	// callback is not malformed; the caller may retry.
	ErrPaymentUnavailable = errors.New("payment: gateway unavailable")
)

// Payment providers: a server-hosted checkout that fronts an external payment
// gateway (CryptoBot, Heleket, Platega, ...) for Stars and Premium fiat
// purchases. A PaymentIntent is the durable link between one MTProto payment
// form and one provider invoice: the RPC layer creates it when the form is
// issued, the provider callback flips it to paid, and settlement reads it back
// before crediting the buyer.

// PaymentProductKind identifies what a checkout buys. It mirrors the Stars and
// Premium purchase aggregates but is protocol-agnostic.
type PaymentProductKind string

const (
	PaymentProductStarsTopup    PaymentProductKind = "stars_topup"
	PaymentProductStarsGift     PaymentProductKind = "stars_gift"
	PaymentProductStarsGiveaway PaymentProductKind = "stars_giveaway"
	PaymentProductPremium       PaymentProductKind = "premium"
	PaymentProductPremiumGift   PaymentProductKind = "premium_gift"
	// PaymentProductWalletTopup buys crypto into the buyer's wallet through an
	// on-ramp gateway; settlement credits the internal TON wallet.
	PaymentProductWalletTopup PaymentProductKind = "wallet_topup"
)

// PaymentIntentStatus is the durable lifecycle of one provider invoice. The
// only forward transitions are pending->paid and pending->failed/expired; a
// paid intent is terminal and drives settlement exactly once.
type PaymentIntentStatus string

const (
	PaymentIntentPending PaymentIntentStatus = "pending"
	PaymentIntentPaid    PaymentIntentStatus = "paid"
	PaymentIntentFailed  PaymentIntentStatus = "failed"
	PaymentIntentExpired PaymentIntentStatus = "expired"
)

// PaymentIntent binds one payment form to one external provider invoice.
//
// Display fields are what the client showed and what settlement validates;
// charge fields are what the provider actually invoiced (they may differ when
// the provider's currency differs from the display currency).
type PaymentIntent struct {
	Token             string
	FormID            int64
	BuyerUserID       int64
	Product           PaymentProductKind
	Provider          string
	ProviderPaymentID string
	PayURL            string
	// QRPayload, when set, is a payment string (for example a weixin:// or
	// qr.alipay.com link) that the checkout page renders as a scannable QR code
	// instead of a redirect link. Gateways that return only a QR payload leave
	// PayURL empty.
	QRPayload       string
	DisplayCurrency string
	DisplayAmount   int64
	ChargeCurrency  string
	ChargeAmount    string
	// CryptoAmountNanoton is what settlement credits to the wallet for a
	// wallet_topup intent; zero for the Stars/Premium products.
	CryptoAmountNanoton int64
	Status              PaymentIntentStatus
	CreatedAt           int
	ExpiresAt           int
	PaidAt              int
	SettledAt           int
	// SettleAttempts counts reconciler failures; once it reaches the configured
	// limit the intent leaves the sweep queue with NeedsAttention set so it does
	// not block newer intents and an operator is expected to intervene.
	SettleAttempts int
	NeedsAttention bool
}

// Paid reports whether the intent has been confirmed by the provider.
func (p PaymentIntent) Paid() bool { return p.Status == PaymentIntentPaid }

// PaymentProviderInfo is the admin-facing summary of a configured provider.
type PaymentProviderInfo struct {
	ID          string
	DisplayName string
	Kind        string
	Currency    string
}

// StarsTopupTier is one Stars package in the active provider's currency.
// Amount is in the currency's minor unit (cents/kopecks), matching
// tg.StarsTopupOption.Amount.
type StarsTopupTier struct {
	Stars    int64
	Currency string
	Amount   int64
}

// PaymentCheckoutRequest asks the provider layer to open a checkout for one
// already-issued form. Currency/Amount are the display values the client sent;
// the provider layer converts to the provider's currency when they differ.
type PaymentCheckoutRequest struct {
	BuyerUserID int64
	FormID      int64
	Product     PaymentProductKind
	Stars       int64
	Currency    string
	Amount      int64
	Title       string
	Description string
	ReturnURL   string
	// Provider optionally pins the gateway id (on-ramp); empty selects by currency.
	Provider string
	// CryptoAmountNanoton is credited to the wallet on settlement of a
	// wallet_topup intent.
	CryptoAmountNanoton int64
}

// PaymentCheckoutResult is the created provider checkout: the intent token the
// checkout page and credentials carry, plus the provider's pay URL.
type PaymentCheckoutResult struct {
	Token    string
	Provider string
	PayURL   string
}
