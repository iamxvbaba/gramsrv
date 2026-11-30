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
// starting grant of the given kind, recording one claim against the account's
// signup address when it may.
//
// The claim is always written before any balance row is locked, matching the
// paid-reaction grant path, so two concurrent grant paths cannot deadlock by
// taking the claim and balance rows in opposite orders.
//
// Only the client address observed by the server at signup is trusted (the
// client-declared device tuple is not). Accounts with no recorded address
// (legacy rows, bots, tests) are always allowed and keep the previous
// per-account behavior; a disabled lock likewise imposes no restriction.
func startingGrantAllowedTx(ctx context.Context, tx pgx.Tx, kind startinggrant.Kind, userID int64, lock *startinggrant.Lock) (bool, error) {
	if !lock.Enabled() {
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
	fingerprint := lock.Fingerprint(kind, ip)
	if fingerprint == "" {
		return true, nil
	}
	// Serialize concurrent grants for the same address so the budget check and
	// the insert cannot interleave past MaxPerAddress. The key is the XOR of two
	// 64-bit hashes: Postgres rejects a NUL byte inside a text value, so the kind
	// and fingerprint must not be concatenated with one.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0) # hashtextextended($2, 0))`, string(kind), fingerprint); err != nil {
		return false, fmt.Errorf("lock starting grant address: %w", err)
	}
	var used int64
	if err := tx.QueryRow(ctx, `
SELECT count(*) FROM starting_grant_claims
WHERE kind = $1 AND fingerprint = $2 AND claimed_at >= now() - ($3 * interval '1 second')`,
		string(kind), fingerprint, lock.Window.Seconds()).Scan(&used); err != nil {
		return false, fmt.Errorf("count starting grant claims: %w", err)
	}
	if used >= int64(lock.MaxPerAddress) {
		return false, nil
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO starting_grant_claims (kind, fingerprint, user_id) VALUES ($1, $2, $3)`,
		string(kind), fingerprint, userID); err != nil {
		return false, fmt.Errorf("claim starting grant: %w", err)
	}
	return true, nil
}

// PruneStartingGrantClaims deletes starting-grant claims older than the cutoff,
// bounding the retention of the per-address budget to the rolling window.
// user_id is intentionally left dangling (no FK) so the budget survives account
// deletion.
func (s *StarsStore) PruneStartingGrantClaims(ctx context.Context, olderThan time.Time) (int64, error) {
	tag, err := s.db.Exec(ctx, `DELETE FROM starting_grant_claims WHERE claimed_at < $1`, olderThan)
	if err != nil {
		return 0, fmt.Errorf("prune starting grant claims: %w", err)
	}
	return tag.RowsAffected(), nil
}
