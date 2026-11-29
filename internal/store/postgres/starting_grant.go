package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"telesrv/internal/domain"
)

// startingGrantAllowedTx reports whether userID may receive the one-time
// starting grant of the given kind, atomically claiming the account's signup
// device fingerprint when it may.
//
// When the account has a recorded signup fingerprint, the (kind, fingerprint)
// row is inserted into starting_grant_claims: the first account to attempt the
// grant wins it, every account later created from the same IP + device tuple is
// denied. Accounts without a fingerprint (legacy accounts, bots, and callers
// with no client metadata) are always allowed and keep the previous behavior.
//
// Call it inside the grant transaction, before crediting, so the claim and the
// balance commit together.
func startingGrantAllowedTx(ctx context.Context, tx pgx.Tx, kind domain.StartingGrantKind, userID int64) (bool, error) {
	var fingerprint string
	err := tx.QueryRow(ctx, `SELECT fingerprint FROM user_signup_fingerprints WHERE user_id = $1`, userID).Scan(&fingerprint)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return true, nil
	case err != nil:
		return false, fmt.Errorf("load signup fingerprint: %w", err)
	case fingerprint == "":
		return true, nil
	}
	tag, err := tx.Exec(ctx, `
INSERT INTO starting_grant_claims (kind, fingerprint, user_id) VALUES ($1, $2, $3)
ON CONFLICT (kind, fingerprint) DO NOTHING`, string(kind), fingerprint, userID)
	if err != nil {
		return false, fmt.Errorf("claim starting grant: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}
