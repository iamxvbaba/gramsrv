package postgres

import (
	"bytes"
	"context"
	"testing"
	"time"

	"telesrv/internal/domain"
	"telesrv/internal/startinggrant"
)

// TestStartingGrantAddressBudgetPostgres regresses the account-recreation farm
// fix: a one-time starting grant is bounded by a rolling per-address budget,
// independently for the Stars and internal-TON ledgers. IPv4 is host-exact,
// IPv6 collapses to its /56, and an account with no recorded address keeps the
// previous per-account behavior.
func TestStartingGrantAddressBudgetPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	users := NewUserStore(pool)
	suffix := randomSuffix(t)
	lock := &startinggrant.Lock{
		Pepper:        bytes.Repeat([]byte{0x42}, startinggrant.PepperBytes),
		MaxPerAddress: 2,
		Window:        90 * 24 * time.Hour,
	}

	create := func(tag string) domain.User {
		t.Helper()
		u, err := users.Create(ctx, domain.User{AccessHash: 94, Phone: "+1667" + suffix + tag, FirstName: "GrantBudget"})
		if err != nil {
			t.Fatalf("create user %s: %v", tag, err)
		}
		return u
	}
	const (
		ipv4A = "203.0.113.10"
		ipv4B = "198.51.100.20"
		v6a   = "2001:db8:1:2::1"
		v6b   = "2001:db8:1:2::ffff"
	)
	first := create("01")
	second := create("02")
	third := create("03")
	otherV4 := create("04")
	v6One := create("05")
	v6Two := create("06")
	v6Three := create("07")
	v6Other := create("09")
	anon := create("08")
	setIP := func(u domain.User, ip string) {
		t.Helper()
		if err := users.SetSignupIP(ctx, u.ID, ip); err != nil {
			t.Fatalf("set signup ip for %d: %v", u.ID, err)
		}
	}
	setIP(first, ipv4A)
	setIP(second, ipv4A)
	setIP(third, ipv4A)
	setIP(otherV4, ipv4B)
	setIP(v6One, v6a)
	setIP(v6Two, v6b)
	// A different /64 that still sits inside the same /56 as v6a/v6b.
	setIP(v6Three, "2001:db8:1:7::1")
	// A different /56 gets its own budget.
	setIP(v6Other, "2001:db8:9::1")

	ids := []int64{first.ID, second.ID, third.ID, otherV4.ID, v6One.ID, v6Two.ID, v6Three.ID, v6Other.ID, anon.ID}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM starting_grant_claims WHERE user_id = ANY($1)", ids)
		_, _ = pool.Exec(ctx, "DELETE FROM user_signup_ips WHERE user_id = ANY($1)", ids)
		_, _ = pool.Exec(ctx, "DELETE FROM stars_transactions WHERE user_id = ANY($1)", ids)
		_, _ = pool.Exec(ctx, "DELETE FROM stars_balances WHERE user_id = ANY($1)", ids)
		_, _ = pool.Exec(ctx, "DELETE FROM ton_transactions WHERE user_id = ANY($1)", ids)
		_, _ = pool.Exec(ctx, "DELETE FROM ton_balances WHERE user_id = ANY($1)", ids)
		_, _ = pool.Exec(ctx, "DELETE FROM users WHERE id = ANY($1)", ids)
	})

	stars := NewStarsStore(pool, WithStarsStartingGrantLock(lock))
	grant := func(u domain.User) (domain.StarsBalance, bool) {
		t.Helper()
		bal, applied, err := stars.EnsureGrant(ctx, u.ID, 1000, 1700000000)
		if err != nil {
			t.Fatalf("EnsureGrant(%d): %v", u.ID, err)
		}
		return bal, applied
	}
	// Two grants per IPv4 address; the third is denied with zero credit.
	if bal, applied := grant(first); !applied || bal.Balance != 1000 {
		t.Fatalf("first = %+v applied %v, want 1000 applied", bal, applied)
	}
	if bal, applied := grant(second); !applied || bal.Balance != 1000 {
		t.Fatalf("second = %+v applied %v, want 1000 applied", bal, applied)
	}
	if bal, applied := grant(third); applied || bal.Balance != 0 || !bal.Granted {
		t.Fatalf("third = %+v applied %v, want 0 granted not applied", bal, applied)
	}
	// A different IPv4 host has its own budget.
	if bal, applied := grant(otherV4); !applied || bal.Balance != 1000 {
		t.Fatalf("other IPv4 = %+v applied %v, want 1000 applied", bal, applied)
	}
	// IPv6: hosts in one /56 -- even across /64s -- share a budget; the third is denied.
	if bal, applied := grant(v6One); !applied || bal.Balance != 1000 {
		t.Fatalf("v6 one = %+v applied %v, want 1000 applied", bal, applied)
	}
	if bal, applied := grant(v6Two); !applied || bal.Balance != 1000 {
		t.Fatalf("v6 two = %+v applied %v, want 1000 applied", bal, applied)
	}
	if bal, applied := grant(v6Three); applied || bal.Balance != 0 {
		t.Fatalf("v6 three = %+v applied %v, want 0 not applied", bal, applied)
	}
	// A different /56 has its own budget.
	if bal, applied := grant(v6Other); !applied || bal.Balance != 1000 {
		t.Fatalf("v6 other /56 = %+v applied %v, want 1000 applied", bal, applied)
	}
	// No recorded address: unchanged per-account behavior.
	if bal, applied := grant(anon); !applied || bal.Balance != 1000 {
		t.Fatalf("anonymous = %+v applied %v, want 1000 applied", bal, applied)
	}

	// The internal TON ledger has its own budget (same addresses, own kind).
	tons := NewStarGiftLifecycleStore(pool, nil, 5_000, WithStarGiftStartingGrantLock(lock))
	ton := func(u domain.User) int64 {
		t.Helper()
		got, err := tons.TonBalance(ctx, u.ID)
		if err != nil {
			t.Fatalf("TonBalance(%d): %v", u.ID, err)
		}
		return got
	}
	if got := ton(first); got != 5_000 {
		t.Fatalf("TON first = %d, want 5000", got)
	}
	if got := ton(second); got != 5_000 {
		t.Fatalf("TON second = %d, want 5000", got)
	}
	if got := ton(third); got != 0 {
		t.Fatalf("TON third = %d, want 0", got)
	}
	if got := ton(v6One); got != 5_000 {
		t.Fatalf("TON v6 one = %d, want 5000", got)
	}
	if got := ton(v6Two); got != 5_000 {
		t.Fatalf("TON v6 two = %d, want 5000", got)
	}
	if got := ton(v6Three); got != 0 {
		t.Fatalf("TON v6 three = %d, want 0", got)
	}
	if got := ton(v6Other); got != 5_000 {
		t.Fatalf("TON v6 other /56 = %d, want 5000", got)
	}

	// Retention prunes claims once they fall out of the window.
	var before int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM starting_grant_claims WHERE user_id = ANY($1)`, ids).Scan(&before); err != nil {
		t.Fatalf("count claims: %v", err)
	}
	if before == 0 {
		t.Fatal("expected claims to have been recorded")
	}
	if _, err := pool.Exec(ctx, `UPDATE starting_grant_claims SET claimed_at = now() - interval '100 days' WHERE user_id = ANY($1)`, ids); err != nil {
		t.Fatalf("age claims: %v", err)
	}
	pruned, err := stars.PruneStartingGrantClaims(ctx, time.Now().UTC().Add(-lock.Window))
	if err != nil || pruned != before {
		t.Fatalf("prune = %d err %v, want %d", pruned, err, before)
	}
}
