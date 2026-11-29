package postgres

import (
	"context"
	"testing"

	"telesrv/internal/domain"
)

// TestStartingGrantDeviceLockPostgres regresses the account-recreation farm fix:
// a one-time starting grant is claimable by only one account per signup device
// fingerprint, independently for the Stars and internal-TON ledgers, while an
// account with no fingerprint keeps the previous per-account behavior.
func TestStartingGrantDeviceLockPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	users := NewUserStore(pool)
	suffix := randomSuffix(t)

	create := func(tag string) domain.User {
		t.Helper()
		u, err := users.Create(ctx, domain.User{AccessHash: 94, Phone: "+1667" + suffix + tag, FirstName: "GrantLock"})
		if err != nil {
			t.Fatalf("create user %s: %v", tag, err)
		}
		return u
	}
	first := create("01")
	second := create("02")
	anon := create("03")

	const fingerprint = "test-fingerprint-shared-device"
	for _, u := range []domain.User{first, second} {
		if err := users.SetSignupFingerprint(ctx, u.ID, fingerprint); err != nil {
			t.Fatalf("set fingerprint for %d: %v", u.ID, err)
		}
	}
	ids := []int64{first.ID, second.ID, anon.ID}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM starting_grant_claims WHERE fingerprint = $1", fingerprint)
		_, _ = pool.Exec(ctx, "DELETE FROM user_signup_fingerprints WHERE user_id = ANY($1)", ids)
		_, _ = pool.Exec(ctx, "DELETE FROM stars_transactions WHERE user_id = ANY($1)", ids)
		_, _ = pool.Exec(ctx, "DELETE FROM stars_balances WHERE user_id = ANY($1)", ids)
		_, _ = pool.Exec(ctx, "DELETE FROM ton_transactions WHERE user_id = ANY($1)", ids)
		_, _ = pool.Exec(ctx, "DELETE FROM ton_balances WHERE user_id = ANY($1)", ids)
		_, _ = pool.Exec(ctx, "DELETE FROM users WHERE id = ANY($1)", ids)
	})

	stars := NewStarsStore(pool)

	// The first account from the device wins the Stars grant.
	bal, applied, err := stars.EnsureGrant(ctx, first.ID, 1000, 1700000000)
	if err != nil || !applied || bal.Balance != 1000 || !bal.Granted {
		t.Fatalf("first Stars grant = %+v applied %v err %v, want 1000 granted applied", bal, applied, err)
	}
	// The second account from the same device is locked out: no credit, no error,
	// marked granted so it never retries.
	bal, applied, err = stars.EnsureGrant(ctx, second.ID, 1000, 1700000001)
	if err != nil || applied || bal.Balance != 0 || !bal.Granted {
		t.Fatalf("second Stars grant = %+v applied %v err %v, want 0 granted not applied", bal, applied, err)
	}
	if _, err := stars.ListTransactions(ctx, second.ID, domain.StarsTransactionQuery{Limit: 10}); err != nil {
		t.Fatalf("second ledger: %v", err)
	}
	// An account with no recorded fingerprint still gets the grant.
	if bal, applied, err := stars.EnsureGrant(ctx, anon.ID, 1000, 1700000002); err != nil || !applied || bal.Balance != 1000 {
		t.Fatalf("anonymous Stars grant = %+v applied %v err %v, want 1000 applied", bal, applied, err)
	}

	// The internal TON ledger is claimed independently (same device, own kind).
	tons := NewStarGiftLifecycleStore(pool, nil, 5_000)
	if got, err := tons.TonBalance(ctx, first.ID); err != nil || got != 5_000 {
		t.Fatalf("first TON grant = %d err %v, want 5000", got, err)
	}
	if got, err := tons.TonBalance(ctx, second.ID); err != nil || got != 0 {
		t.Fatalf("second TON grant = %d err %v, want 0", got, err)
	}
	if got, err := tons.TonBalance(ctx, anon.ID); err != nil || got != 5_000 {
		t.Fatalf("anonymous TON grant = %d err %v, want 5000", got, err)
	}
}
