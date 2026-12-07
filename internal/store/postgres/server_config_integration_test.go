package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"

	"telesrv/internal/store"
)

// TestServerConfigStorePostgres exercises the transactional apply, optimistic
// concurrency, rollback-as-new-revision and hash-only change log against the
// real schema. Skipped unless TELESRV_TEST_POSTGRES_DSN names a *test* database.
func TestServerConfigStorePostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	// The tables are global to the test database; start and end clean so the
	// test is deterministic regardless of a previous partial run.
	reset := func() {
		if _, err := pool.Exec(ctx, `TRUNCATE config_changes, config_revisions, server_config RESTART IDENTITY`); err != nil {
			t.Fatalf("truncate: %v", err)
		}
		if _, err := pool.Exec(ctx, `ALTER SEQUENCE server_config_version_seq RESTART WITH 1`); err != nil {
			t.Fatalf("restart sequence: %v", err)
		}
	}
	reset()
	t.Cleanup(reset)

	s := NewServerConfigStore(pool, func(string) string { return "server-networking" })

	if v, err := s.CurrentVersion(ctx); err != nil || v != 0 {
		t.Fatalf("initial version = %d err=%v", v, err)
	}

	version, err := s.ApplyRevision(ctx, 0, "alice", "listen", []store.ConfigChangeInput{
		{Key: "TELESRV_LISTEN", Value: "0.0.0.0:2398", Action: store.ConfigChangeSet, FeatureID: "server-networking"},
	})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if version != 1 {
		t.Fatalf("version = %d, want 1", version)
	}

	if _, err := s.ApplyRevision(ctx, 0, "bob", "stale", nil); !errors.Is(err, store.ErrConfigVersionConflict) {
		t.Fatalf("stale apply = %v, want ErrConfigVersionConflict", err)
	}

	changes, err := s.ListChanges(ctx, 1)
	if err != nil {
		t.Fatalf("list changes: %v", err)
	}
	if len(changes) != 1 || changes[0].ConfigKey != "TELESRV_LISTEN" {
		t.Fatalf("changes = %+v", changes)
	}
	// CFG-013: only hashes, never the plaintext.
	if changes[0].NewHash == "" || strings.Contains(changes[0].NewHash, "0.0.0.0") || len(changes[0].NewHash) != 64 {
		t.Fatalf("new hash = %q, want a 64-char SHA-256 hash", changes[0].NewHash)
	}

	if _, err := s.ApplyRevision(ctx, 1, "alice", "port", []store.ConfigChangeInput{
		{Key: "TELESRV_LISTEN", Value: "0.0.0.0:2599", Action: store.ConfigChangeSet, FeatureID: "server-networking"},
	}); err != nil {
		t.Fatalf("second apply: %v", err)
	}
	rollbackVersion, err := s.RollbackTo(ctx, 2, 1, "alice", "revert")
	if err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if rollbackVersion != 3 {
		t.Fatalf("rollback version = %d, want 3", rollbackVersion)
	}
	values, err := s.ListServerConfig(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(values) != 1 || values[0].Value != "0.0.0.0:2398" {
		t.Fatalf("after rollback values = %+v", values)
	}
	// Revision 2 still exists: rollback created a new revision (CFG-014).
	revs, hasMore, err := s.ListRevisions(ctx, 10, 0)
	if err != nil || hasMore {
		t.Fatalf("list revisions: err=%v hasMore=%v", err, hasMore)
	}
	if len(revs) != 3 || revs[0].Version != 3 {
		t.Fatalf("revisions = %+v", revs)
	}
	if forFeature, err := s.ListRevisionsForFeature(ctx, "server-networking", 10); err != nil || len(forFeature) != 3 {
		t.Fatalf("feature revisions = %v err=%v", forFeature, err)
	}

	// The snapshot and change rows must never carry a secret-looking plaintext.
	if _, err := s.ApplyRevision(ctx, 3, "alice", "delete", []store.ConfigChangeInput{
		{Key: "TELESRV_LISTEN", Action: store.ConfigChangeDelete, FeatureID: "server-networking"},
	}); err != nil {
		t.Fatalf("delete apply: %v", err)
	}
	values, _ = s.ListServerConfig(ctx)
	if len(values) != 0 {
		t.Fatalf("after delete values = %+v, want empty", values)
	}
}
