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
	// AttachPaymentIntentProvider records the provider invoice id and pay URL
	// once the external checkout has been created.
	AttachPaymentIntentProvider(ctx context.Context, token, provider, providerPaymentID, payURL string) error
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
	// settle because the client never came back to finalize.
	PaidUnsettledPaymentIntents(ctx context.Context, limit int) ([]domain.PaymentIntent, error)
	// ListPaymentIntents returns the most recent intents for the admin panel.
	ListPaymentIntents(ctx context.Context, limit int) ([]domain.PaymentIntent, error)
}
