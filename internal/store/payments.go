package store

import (
	"context"
	"errors"

	"telesrv/internal/domain"
)

// ErrPaymentIntentExists is returned when a checkout token is created twice.
var ErrPaymentIntentExists = errors.New("payment intent already exists")

// PaymentIntentStore persists payment-provider checkout intents. An intent is
// created when a fiat form is issued, flipped to paid by a verified provider
// callback, and read back by settlement. Every transition is idempotent: a
// replayed callback must never advance a paid intent again.
type PaymentIntentStore interface {
	// CreatePaymentIntent persists a new pending intent. A duplicate token is
	// rejected by the unique index and returned as an error.
	CreatePaymentIntent(ctx context.Context, intent domain.PaymentIntent) (domain.PaymentIntent, error)
	// AttachPaymentIntentProvider records the provider invoice id, pay URL (or
	// QR payload for gateways with no hosted page) and the gateway's own expiry
	// once the external checkout has been created. The stored expiry is never
	// moved earlier, so an intent is not expired before the gateway does.
	AttachPaymentIntentProvider(ctx context.Context, token, provider, providerPaymentID, payURL, qrPayload string, expiresAt int) error
	// PaymentIntentByToken looks up one intent by its public checkout token.
	PaymentIntentByToken(ctx context.Context, token string) (domain.PaymentIntent, bool, error)
	// PaymentIntentByProvider looks up one intent by provider + provider id.
	PaymentIntentByProvider(ctx context.Context, provider, providerPaymentID string) (domain.PaymentIntent, bool, error)
	// MarkPaymentIntentPaid flips a pending intent to paid exactly once,
	// returning the resulting intent and whether it transitioned.
	MarkPaymentIntentPaid(ctx context.Context, provider, providerPaymentID string, paidAt int) (domain.PaymentIntent, bool, error)
	// MarkPaymentIntentStatus sets a terminal non-paid status.
	MarkPaymentIntentStatus(ctx context.Context, token string, status domain.PaymentIntentStatus) error
	// MarkPaymentIntentSettled stamps a paid intent as settled so the
	// reconciler does not settle it again.
	MarkPaymentIntentSettled(ctx context.Context, token string, settledAt int) error
	// PaidUnsettledPaymentIntents returns paid intents the reconciler must
	// settle because the client never came back to finalize. Intents flagged
	// needs_attention are excluded so an unsettleable row cannot block newer
	// ones.
	PaidUnsettledPaymentIntents(ctx context.Context, limit int) ([]domain.PaymentIntent, error)
	// RecordPaymentIntentSettleFailure counts one settlement failure and, once
	// attempts reaches maxAttempts, sets needs_attention so the intent leaves
	// the sweep queue.
	RecordPaymentIntentSettleFailure(ctx context.Context, token string, maxAttempts int) error
	// ExpirePendingPaymentIntents flips pending intents past their expiry to
	// expired, returning how many changed.
	ExpirePendingPaymentIntents(ctx context.Context, now, limit int) (int, error)
	// DeleteTerminalPaymentIntents removes expired/failed intents older than
	// before, returning how many were deleted (retention). Settled (paid) rows
	// are kept as the purchase audit trail.
	DeleteTerminalPaymentIntents(ctx context.Context, before, limit int) (int, error)
	// ResetPaymentIntentAttention clears the needs_attention flag and attempt
	// counter so a flagged paid intent re-enters the reconciler sweep.
	ResetPaymentIntentAttention(ctx context.Context, token string) (bool, error)
	// ListPaymentIntents returns the most recent intents for the admin panel.
	ListPaymentIntents(ctx context.Context, limit int) ([]domain.PaymentIntent, error)
}
