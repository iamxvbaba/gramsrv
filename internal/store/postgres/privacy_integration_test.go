package postgres

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5/pgconn"

	"telesrv/internal/domain"
)

// TestPrivacyRulesDoNotAllocateAccountPts protects the protocol boundary:
// account privacy is authoritative absolute state, not a message-box event.
func TestPrivacyRulesDoNotAllocateAccountPts(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	users := NewUserStore(pool)
	suffix := randomSuffix(t)
	user, err := users.Create(ctx, domain.User{
		AccessHash: 9201,
		Phone:      "+1665" + suffix + "01",
		FirstName:  "PrivacyPts",
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM users WHERE id = $1", user.ID)
	})
	var privacyPayloadTableAbsent bool
	if err := pool.QueryRow(ctx, `
SELECT to_regclass('public.user_update_privacy_payloads') IS NULL`).Scan(&privacyPayloadTableAbsent); err != nil {
		t.Fatalf("inspect privacy payload schema: %v", err)
	}
	if !privacyPayloadTableAbsent {
		t.Fatal("development-only user_update_privacy_payloads table still exists")
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO user_update_events (user_id, pts, pts_count, date, event_type)
VALUES ($1, 1, 1, 1700000000, 'privacy')`, user.ID); err == nil {
		t.Fatal("development-only privacy update event type is still accepted")
	} else {
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != pgerrcode.CheckViolation {
			t.Fatalf("insert privacy update event error=%v, want check violation", err)
		}
	}

	type updateFootprint struct {
		eventCount   int
		maxPts       int
		outboxCount  int
		watermarkRow int
		watermarkPts int
	}
	readFootprint := func() updateFootprint {
		t.Helper()
		var got updateFootprint
		if err := pool.QueryRow(ctx, `
SELECT count(*), COALESCE(max(pts), 0)
FROM user_update_events
WHERE user_id = $1`, user.ID).Scan(&got.eventCount, &got.maxPts); err != nil {
			t.Fatalf("read update events footprint: %v", err)
		}
		if err := pool.QueryRow(ctx, `
SELECT count(*)
FROM dispatch_outbox
WHERE target_user_id = $1`, user.ID).Scan(&got.outboxCount); err != nil {
			t.Fatalf("read outbox footprint: %v", err)
		}
		if err := pool.QueryRow(ctx, `
SELECT count(*), COALESCE(max(contiguous_pts), 0)
FROM user_update_watermarks
WHERE user_id = $1`, user.ID).Scan(&got.watermarkRow, &got.watermarkPts); err != nil {
			t.Fatalf("read update watermark footprint: %v", err)
		}
		return got
	}

	before := readFootprint()
	store := NewPrivacyStore(pool)
	want := domain.PrivacyRules{
		OwnerUserID: user.ID,
		Key:         domain.PrivacyKeyPhoneNumber,
		Rules:       []domain.PrivacyRule{{Kind: domain.PrivacyRuleDisallowAll}},
	}
	if err := store.SetPrivacyRules(ctx, want); err != nil {
		t.Fatalf("set privacy rules: %v", err)
	}
	got, found, err := store.GetPrivacyRules(ctx, user.ID, want.Key)
	if err != nil || !found {
		t.Fatalf("get privacy rules: found=%v err=%v", found, err)
	}
	if len(got.Rules) != 1 || got.Rules[0].Kind != domain.PrivacyRuleDisallowAll {
		t.Fatalf("stored privacy rules=%+v, want disallow_all", got)
	}
	after := readFootprint()
	if after != before {
		t.Fatalf("privacy write changed PTS footprint: before=%+v after=%+v", before, after)
	}
}

func TestNoPaidMessagesTokenStorePostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	suffix := randomSuffix(t)
	users := NewUserStore(pool)
	owner, err := users.Create(ctx, domain.User{
		AccessHash: 9202,
		Phone:      "+1666" + suffix + "01",
		FirstName:  "TokenOwner",
	})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM users WHERE id = $1", owner.ID)
	})
	store := NewPrivacyStore(pool)
	hash := sha256.Sum256([]byte("npm1_postgres_test_token"))
	token := domain.NoPaidMessagesToken{
		OwnerUserID: owner.ID,
		TokenHash:   hash,
		Expires:     1_700_003_600,
		Temporary:   true,
		CreatedAt:   1_700_000_000,
	}
	if err := store.SaveNoPaidMessagesToken(ctx, token, false); err != nil {
		t.Fatalf("save token: %v", err)
	}
	got, found, err := store.GetNoPaidMessagesToken(ctx, owner.ID, hash)
	if err != nil || !found {
		t.Fatalf("get token found=%v err=%v", found, err)
	}
	if got != token {
		t.Fatalf("token = %+v, want %+v", got, token)
	}
	if err := store.SaveNoPaidMessagesToken(ctx, domain.NoPaidMessagesToken{
		OwnerUserID: owner.ID,
		TokenHash:   [32]byte{1},
		CreatedAt:   1_700_000_001,
	}, false); err != nil {
		t.Fatalf("save second token: %v", err)
	}
	if err := store.RevokeNoPaidMessagesTokens(ctx, owner.ID); err != nil {
		t.Fatalf("revoke tokens: %v", err)
	}
	got, found, err = store.GetNoPaidMessagesToken(ctx, owner.ID, hash)
	if err != nil || !found || !got.Revoked {
		t.Fatalf("revoked token found=%v err=%v token=%+v, want revoked", found, err, got)
	}
	if _, found, err := store.GetNoPaidMessagesToken(ctx, owner.ID, sha256.Sum256([]byte("missing"))); err != nil || found {
		t.Fatalf("missing token found=%v err=%v, want false/nil", found, err)
	}
}
