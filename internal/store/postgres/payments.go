package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"telesrv/internal/domain"
	"telesrv/internal/store"
	"telesrv/internal/store/postgres/sqlcgen"
)

// PaymentIntentStore implements store.PaymentIntentStore with PostgreSQL.
// Every lifecycle transition is a single guarded UPDATE, so a replayed provider
// callback can never advance a paid intent twice.
type PaymentIntentStore struct {
	db sqlcgen.DBTX
}

// NewPaymentIntentStore creates a PaymentIntentStore on top of a pgx pool.
func NewPaymentIntentStore(db sqlcgen.DBTX) *PaymentIntentStore {
	return &PaymentIntentStore{db: db}
}

const paymentIntentColumns = `token, form_id, buyer_user_id, product, provider, provider_payment_id, pay_url,
	display_currency, display_amount, charge_currency, charge_amount, status, created_at, expires_at, paid_at, settled_at`

func scanPaymentIntent(row pgx.Row) (domain.PaymentIntent, error) {
	var intent domain.PaymentIntent
	err := row.Scan(
		&intent.Token, &intent.FormID, &intent.BuyerUserID, &intent.Product, &intent.Provider,
		&intent.ProviderPaymentID, &intent.PayURL, &intent.DisplayCurrency, &intent.DisplayAmount,
		&intent.ChargeCurrency, &intent.ChargeAmount, &intent.Status, &intent.CreatedAt,
		&intent.ExpiresAt, &intent.PaidAt, &intent.SettledAt,
	)
	return intent, err
}

func (s *PaymentIntentStore) CreatePaymentIntent(ctx context.Context, intent domain.PaymentIntent) (domain.PaymentIntent, error) {
	row := s.db.QueryRow(ctx, `
		INSERT INTO payment_intents (`+paymentIntentColumns+`)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
		RETURNING `+paymentIntentColumns,
		intent.Token, intent.FormID, intent.BuyerUserID, intent.Product, intent.Provider,
		intent.ProviderPaymentID, intent.PayURL, intent.DisplayCurrency, intent.DisplayAmount,
		intent.ChargeCurrency, intent.ChargeAmount, intent.Status, intent.CreatedAt,
		intent.ExpiresAt, intent.PaidAt, intent.SettledAt)
	out, err := scanPaymentIntent(row)
	if err != nil {
		if isUniqueViolation(err) {
			return domain.PaymentIntent{}, fmt.Errorf("create payment intent: %w", store.ErrPaymentIntentExists)
		}
		return domain.PaymentIntent{}, fmt.Errorf("create payment intent: %w", err)
	}
	return out, nil
}

func (s *PaymentIntentStore) AttachPaymentIntentProvider(ctx context.Context, token, provider, providerPaymentID, payURL string) error {
	_, err := s.db.Exec(ctx, `
		UPDATE payment_intents
		SET provider = $2, provider_payment_id = $3, pay_url = $4
		WHERE token = $1`, token, provider, providerPaymentID, payURL)
	if err != nil {
		return fmt.Errorf("attach payment intent provider: %w", err)
	}
	return nil
}

func (s *PaymentIntentStore) PaymentIntentByToken(ctx context.Context, token string) (domain.PaymentIntent, bool, error) {
	row := s.db.QueryRow(ctx, `SELECT `+paymentIntentColumns+` FROM payment_intents WHERE token = $1`, token)
	intent, err := scanPaymentIntent(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.PaymentIntent{}, false, nil
		}
		return domain.PaymentIntent{}, false, fmt.Errorf("get payment intent by token: %w", err)
	}
	return intent, true, nil
}

func (s *PaymentIntentStore) PaymentIntentByProvider(ctx context.Context, provider, providerPaymentID string) (domain.PaymentIntent, bool, error) {
	if providerPaymentID == "" {
		return domain.PaymentIntent{}, false, nil
	}
	row := s.db.QueryRow(ctx, `SELECT `+paymentIntentColumns+` FROM payment_intents WHERE provider = $1 AND provider_payment_id = $2`, provider, providerPaymentID)
	intent, err := scanPaymentIntent(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.PaymentIntent{}, false, nil
		}
		return domain.PaymentIntent{}, false, fmt.Errorf("get payment intent by provider: %w", err)
	}
	return intent, true, nil
}

func (s *PaymentIntentStore) MarkPaymentIntentPaid(ctx context.Context, provider, providerPaymentID string, paidAt int) (domain.PaymentIntent, bool, error) {
	if providerPaymentID == "" {
		return domain.PaymentIntent{}, false, nil
	}
	row := s.db.QueryRow(ctx, `
		UPDATE payment_intents
		SET status = 'paid', paid_at = $3
		WHERE provider = $1 AND provider_payment_id = $2 AND status = 'pending'
		RETURNING `+paymentIntentColumns, provider, providerPaymentID, paidAt)
	intent, err := scanPaymentIntent(row)
	if err == nil {
		return intent, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return domain.PaymentIntent{}, false, fmt.Errorf("mark payment intent paid: %w", err)
	}
	// Either already paid (idempotent replay) or unknown: return the current row
	// so the caller can distinguish replay from a callback for an unknown invoice.
	existing, _, lookupErr := s.PaymentIntentByProvider(ctx, provider, providerPaymentID)
	if lookupErr != nil {
		return domain.PaymentIntent{}, false, lookupErr
	}
	return existing, false, nil
}

func (s *PaymentIntentStore) MarkPaymentIntentStatus(ctx context.Context, token string, status domain.PaymentIntentStatus) error {
	_, err := s.db.Exec(ctx, `
		UPDATE payment_intents
		SET status = $2
		WHERE token = $1 AND status <> 'paid'`, token, status)
	if err != nil {
		return fmt.Errorf("mark payment intent status: %w", err)
	}
	return nil
}

func (s *PaymentIntentStore) MarkPaymentIntentSettled(ctx context.Context, token string, settledAt int) error {
	_, err := s.db.Exec(ctx, `
		UPDATE payment_intents
		SET settled_at = $2
		WHERE token = $1 AND status = 'paid' AND settled_at = 0`, token, settledAt)
	if err != nil {
		return fmt.Errorf("mark payment intent settled: %w", err)
	}
	return nil
}

func (s *PaymentIntentStore) PaidUnsettledPaymentIntents(ctx context.Context, limit int) ([]domain.PaymentIntent, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.Query(ctx, `SELECT `+paymentIntentColumns+` FROM payment_intents
		WHERE status = 'paid' AND settled_at = 0
		ORDER BY paid_at ASC LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("list paid unsettled payment intents: %w", err)
	}
	defer rows.Close()
	return scanPaymentIntents(rows)
}

func (s *PaymentIntentStore) ListPaymentIntents(ctx context.Context, limit int) ([]domain.PaymentIntent, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.Query(ctx, `SELECT `+paymentIntentColumns+` FROM payment_intents
		ORDER BY created_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("list payment intents: %w", err)
	}
	defer rows.Close()
	return scanPaymentIntents(rows)
}

func scanPaymentIntents(rows pgx.Rows) ([]domain.PaymentIntent, error) {
	var out []domain.PaymentIntent
	for rows.Next() {
		intent, err := scanPaymentIntent(rows)
		if err != nil {
			return nil, fmt.Errorf("scan payment intent: %w", err)
		}
		out = append(out, intent)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate payment intents: %w", err)
	}
	return out, nil
}
