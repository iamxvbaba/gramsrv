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

const paymentIntentColumns = `token, form_id, buyer_user_id, product, provider, provider_payment_id, pay_url, qr_payload,
	display_currency, display_amount, charge_currency, charge_amount, status, created_at, expires_at, paid_at, settled_at,
	settle_attempts, needs_attention, crypto_amount_nanoton`

func scanPaymentIntent(row pgx.Row) (domain.PaymentIntent, error) {
	var intent domain.PaymentIntent
	err := row.Scan(
		&intent.Token, &intent.FormID, &intent.BuyerUserID, &intent.Product, &intent.Provider,
		&intent.ProviderPaymentID, &intent.PayURL, &intent.QRPayload, &intent.DisplayCurrency, &intent.DisplayAmount,
		&intent.ChargeCurrency, &intent.ChargeAmount, &intent.Status, &intent.CreatedAt,
		&intent.ExpiresAt, &intent.PaidAt, &intent.SettledAt, &intent.SettleAttempts, &intent.NeedsAttention,
		&intent.CryptoAmountNanoton,
	)
	return intent, err
}

func (s *PaymentIntentStore) CreatePaymentIntent(ctx context.Context, intent domain.PaymentIntent) (domain.PaymentIntent, error) {
	row := s.db.QueryRow(ctx, `
		INSERT INTO payment_intents (`+paymentIntentColumns+`)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20)
		RETURNING `+paymentIntentColumns,
		intent.Token, intent.FormID, intent.BuyerUserID, intent.Product, intent.Provider,
		intent.ProviderPaymentID, intent.PayURL, intent.QRPayload, intent.DisplayCurrency, intent.DisplayAmount,
		intent.ChargeCurrency, intent.ChargeAmount, intent.Status, intent.CreatedAt,
		intent.ExpiresAt, intent.PaidAt, intent.SettledAt, intent.SettleAttempts, intent.NeedsAttention,
		intent.CryptoAmountNanoton)
	out, err := scanPaymentIntent(row)
	if err != nil {
		if isUniqueViolation(err) {
			return domain.PaymentIntent{}, fmt.Errorf("create payment intent: %w", store.ErrPaymentIntentExists)
		}
		return domain.PaymentIntent{}, fmt.Errorf("create payment intent: %w", err)
	}
	return out, nil
}

func (s *PaymentIntentStore) AttachPaymentIntentProvider(ctx context.Context, token, provider, providerPaymentID, payURL, qrPayload string, expiresAt int) error {
	tag, err := s.db.Exec(ctx, `
		UPDATE payment_intents
		SET provider = $2, provider_payment_id = $3, pay_url = $4, qr_payload = $5,
		    expires_at = GREATEST(expires_at, $6)
		WHERE token = $1 AND status = 'pending'`, token, provider, providerPaymentID, payURL, qrPayload, expiresAt)
	if err != nil {
		return fmt.Errorf("attach payment intent provider: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("attach payment intent provider: intent %q is missing or no longer pending", token)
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
	// A gateway may confirm after our TTL has elapsed (crypto invoices are often
	// longer-lived); a late callback must still settle, so an expired intent is
	// accepted too.
	row := s.db.QueryRow(ctx, `
		UPDATE payment_intents
		SET status = 'paid', paid_at = $3
		WHERE provider = $1 AND provider_payment_id = $2 AND status IN ('pending', 'expired')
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

func (s *PaymentIntentStore) RecordPaymentIntentSettleFailure(ctx context.Context, token string, maxAttempts int) error {
	if maxAttempts <= 0 {
		maxAttempts = 1
	}
	_, err := s.db.Exec(ctx, `
		UPDATE payment_intents
		SET settle_attempts = settle_attempts + 1,
		    needs_attention = (settle_attempts + 1) >= $2
		WHERE token = $1 AND status = 'paid' AND settled_at = 0`, token, maxAttempts)
	if err != nil {
		return fmt.Errorf("record payment intent settle failure: %w", err)
	}
	return nil
}

func (s *PaymentIntentStore) ResetPaymentIntentAttention(ctx context.Context, token string) (bool, error) {
	tag, err := s.db.Exec(ctx, `
		UPDATE payment_intents
		SET needs_attention = FALSE, settle_attempts = 0
		WHERE token = $1 AND status = 'paid' AND settled_at = 0 AND needs_attention = TRUE`, token)
	if err != nil {
		return false, fmt.Errorf("reset payment intent attention: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

func (s *PaymentIntentStore) ExpirePendingPaymentIntents(ctx context.Context, now, limit int) (int, error) {
	if limit <= 0 {
		limit = 500
	}
	tag, err := s.db.Exec(ctx, `
		WITH expired AS (
			SELECT token FROM payment_intents
			WHERE status = 'pending' AND expires_at > 0 AND expires_at <= $1
			ORDER BY expires_at LIMIT $2
		)
		UPDATE payment_intents SET status = 'expired'
		WHERE token IN (SELECT token FROM expired)`, now, limit)
	if err != nil {
		return 0, fmt.Errorf("expire payment intents: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

func (s *PaymentIntentStore) DeleteTerminalPaymentIntents(ctx context.Context, before, limit int) (int, error) {
	if limit <= 0 {
		limit = 500
	}
	tag, err := s.db.Exec(ctx, `
		WITH stale AS (
			SELECT token FROM payment_intents
			WHERE created_at < $1 AND status IN ('expired', 'failed')
			ORDER BY created_at LIMIT $2
		)
		DELETE FROM payment_intents WHERE token IN (SELECT token FROM stale)`, before, limit)
	if err != nil {
		return 0, fmt.Errorf("delete terminal payment intents: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

func (s *PaymentIntentStore) PaidUnsettledPaymentIntents(ctx context.Context, limit int) ([]domain.PaymentIntent, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.Query(ctx, `SELECT `+paymentIntentColumns+` FROM payment_intents
		WHERE status = 'paid' AND settled_at = 0 AND needs_attention = FALSE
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
