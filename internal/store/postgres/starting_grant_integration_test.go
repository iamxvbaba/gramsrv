package postgres

import (
	"bytes"
	"context"
	"testing"
	"time"

	"telesrv/internal/domain"
	"telesrv/internal/startinggrant"
)

// TestStartingGrantDeviceLockPostgres regresses the account-recreation farm fix:
// a one-time starting grant is claimable by only one account per signup IP,
// independently for the Stars and internal-TON ledgers, while an account with no
// recorded IP keeps the previous per-account behavior.
func TestStartingGrantDeviceLockPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	users := NewUserStore(pool)
	suffix := randomSuffix(t)
	pepper := bytes.Repeat([]byte{0x42}, startinggrant.PepperBytes)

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

	const sharedIP = "203.0.113.77"
	for _, u := range []domain.User{first, second} {
		if err := users.SetSignupIP(ctx, u.ID, sharedIP); err != nil {
			t.Fatalf("set signup ip for %d: %v", u.ID, err)
		}
	}
	ids := []int64{first.ID, second.ID, anon.ID}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM starting_grant_claims WHERE user_id = ANY($1)", ids)
		_, _ = pool.Exec(ctx, "DELETE FROM user_signup_ips WHERE user_id = ANY($1)", ids)
		_, _ = pool.Exec(ctx, "DELETE FROM stars_transactions WHERE user_id = ANY($1)", ids)
		_, _ = pool.Exec(ctx, "DELETE FROM stars_balances WHERE user_id = ANY($1)", ids)
		_, _ = pool.Exec(ctx, "DELETE FROM ton_transactions WHERE user_id = ANY($1)", ids)
		_, _ = pool.Exec(ctx, "DELETE FROM ton_balances WHERE user_id = ANY($1)", ids)
		_, _ = pool.Exec(ctx, "DELETE FROM users WHERE id = ANY($1)", ids)
	})

	stars := NewStarsStore(pool, WithStarsStartingGrantPepper(pepper))

	// The first account from the address wins the Stars grant.
	bal, applied, err := stars.EnsureGrant(ctx, first.ID, 1000, 1700000000)
	if err != nil || !applied || bal.Balance != 1000 || !bal.Granted {
		t.Fatalf("first Stars grant = %+v applied %v err %v, want 1000 granted applied", bal, applied, err)
	}
	// The second account from the same address is locked out: no credit, no
	// error, marked granted so it never retries.
	bal, applied, err = stars.EnsureGrant(ctx, second.ID, 1000, 1700000001)
	if err != nil || applied || bal.Balance != 0 || !bal.Granted {
		t.Fatalf("second Stars grant = %+v applied %v err %v, want 0 granted not applied", bal, applied, err)
	}
	// An account with no recorded IP still gets the grant.
	if bal, applied, err := stars.EnsureGrant(ctx, anon.ID, 1000, 1700000002); err != nil || !applied || bal.Balance != 1000 {
		t.Fatalf("anonymous Stars grant = %+v applied %v err %v, want 1000 applied", bal, applied, err)
	}

	// The internal TON ledger is claimed independently (same address, own kind).
	tons := NewStarGiftLifecycleStore(pool, nil, 5_000, WithStarGiftStartingGrantPepper(pepper))
	if got, err := tons.TonBalance(ctx, first.ID); err != nil || got != 5_000 {
		t.Fatalf("first TON grant = %d err %v, want 5000", got, err)
	}
	if got, err := tons.TonBalance(ctx, second.ID); err != nil || got != 0 {
		t.Fatalf("second TON grant = %d err %v, want 0", got, err)
	}
	if got, err := tons.TonBalance(ctx, anon.ID); err != nil || got != 5_000 {
		t.Fatalf("anonymous TON grant = %d err %v, want 5000", got, err)
	}

	// Retention prunes claims past the cutoff, leaving fresh ones alone.
	var before int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM starting_grant_claims WHERE user_id = ANY($1)`, ids).Scan(&before); err != nil {
		t.Fatalf("count claims: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE starting_grant_claims SET claimed_at = now() - interval '10 days' WHERE user_id = ANY($1)`, ids); err != nil {
		t.Fatalf("age claims: %v", err)
	}
	pruned, err := stars.PruneStartingGrantClaims(ctx, time.Now().UTC().Add(-24*time.Hour))
	if err != nil || pruned != before {
		t.Fatalf("prune = %d err %v, want %d", pruned, err, before)
	}
}
