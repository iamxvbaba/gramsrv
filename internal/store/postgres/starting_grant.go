package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"telesrv/internal/startinggrant"
)

// startingGrantAllowedTx reports whether userID may receive the one-time
// starting grant of the given kind, atomically claiming the account's signup IP
// when it may.
//
// The claim is always inserted before any balance row is locked, matching the
// paid-reaction grant path, so two concurrent grant paths cannot deadlock by
// taking the claim and balance rows in opposite orders.
//
// Only the client IP observed by the server at signup is trusted (the
// client-declared device tuple is not). Accounts with no recorded IP (legacy
// rows, bots, tests) are always allowed and keep the previous per-account
// behavior; a missing pepper likewise disables the lock.
func startingGrantAllowedTx(ctx context.Context, tx pgx.Tx, kind startinggrant.Kind, userID int64, pepper []byte) (bool, error) {
	if len(pepper) == 0 {
		return true, nil
	}
	var ip string
	err := tx.QueryRow(ctx, `SELECT ip FROM user_signup_ips WHERE user_id = $1`, userID).Scan(&ip)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return true, nil
	case err != nil:
		return false, fmt.Errorf("load signup ip: %w", err)
	}
	fingerprint := startinggrant.Fingerprint(pepper, kind, ip)
	if fingerprint == "" {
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

// PruneStartingGrantClaims deletes starting-grant claims older than the cutoff,
// bounding the retention of the per-address lock. user_id is intentionally left
// dangling (no FK) so the claim survives account deletion.
func (s *StarsStore) PruneStartingGrantClaims(ctx context.Context, olderThan time.Time) (int64, error) {
	tag, err := s.db.Exec(ctx, `DELETE FROM starting_grant_claims WHERE claimed_at < $1`, olderThan)
	if err != nil {
		return 0, fmt.Errorf("prune starting grant claims: %w", err)
	}
	return tag.RowsAffected(), nil
}
