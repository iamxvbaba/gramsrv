package memory

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"telesrv/internal/store"
)

func TestServerConfigStoreApplyAndConflict(t *testing.T) {
	ctx := context.Background()
	s := NewServerConfigStore(func(string) string { return "f" })

	if v, _ := s.CurrentVersion(ctx); v != 0 {
		t.Fatalf("initial version = %d, want 0", v)
	}

	version, err := s.ApplyRevision(ctx, 0, "alice", "first", []store.ConfigChangeInput{
		{Key: "TELESRV_LISTEN", Value: "0.0.0.0:2398", Action: store.ConfigChangeSet, FeatureID: "server-networking"},
	})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if version != 1 {
		t.Fatalf("version = %d, want 1", version)
	}

	// Optimistic concurrency: a stale expected version is refused.
	if _, err := s.ApplyRevision(ctx, 0, "bob", "stale", nil); !errors.Is(err, store.ErrConfigVersionConflict) {
		t.Fatalf("stale apply err = %v, want ErrConfigVersionConflict", err)
	}

	values, err := s.ListServerConfig(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(values) != 1 || values[0].Key != "TELESRV_LISTEN" || values[0].Value != "0.0.0.0:2398" {
		t.Fatalf("values = %+v", values)
	}

	rev, ok, err := s.GetRevision(ctx, 1)
	if err != nil || !ok {
		t.Fatalf("get revision: ok=%v err=%v", ok, err)
	}
	var snapshot map[string]string
	if err := json.Unmarshal(rev.Snapshot, &snapshot); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if snapshot["TELESRV_LISTEN"] != "0.0.0.0:2398" {
		t.Fatalf("snapshot = %v", snapshot)
	}
}

// TestServerConfigStoreChangesAreHashes proves CFG-013: config_changes carries
// SHA-256 hashes, never the plaintext value.
func TestServerConfigStoreChangesAreHashes(t *testing.T) {
	ctx := context.Background()
	s := NewServerConfigStore(func(string) string { return "f" })
	secretLooking := "supersecretvalue"
	if _, err := s.ApplyRevision(ctx, 0, "alice", "set", []store.ConfigChangeInput{
		{Key: "TELESRV_X", Value: secretLooking, Action: store.ConfigChangeSet, FeatureID: "logging"},
	}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	changes, err := s.ListChanges(ctx, 1)
	if err != nil {
		t.Fatalf("list changes: %v", err)
	}
	if len(changes) != 1 {
		t.Fatalf("changes = %+v", changes)
	}
	ch := changes[0]
	if ch.NewHash == "" || ch.NewHash == secretLooking {
		t.Fatalf("new hash = %q, must be a hash not the value", ch.NewHash)
	}
	if len(ch.NewHash) != 64 || strings.ContainsAny(ch.NewHash, "ghijklmnopqrstuvwxyz") {
		t.Fatalf("new hash %q is not hex SHA-256", ch.NewHash)
	}
	if ch.OldHash != "" {
		t.Fatalf("old hash = %q, want empty for a new key", ch.OldHash)
	}
}

func TestServerConfigStoreRollbackCreatesNewRevision(t *testing.T) {
	ctx := context.Background()
	s := NewServerConfigStore(func(string) string { return "f" })
	if _, err := s.ApplyRevision(ctx, 0, "a", "v1", []store.ConfigChangeInput{
		{Key: "K", Value: "one", Action: store.ConfigChangeSet, FeatureID: "f"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyRevision(ctx, 1, "a", "v2", []store.ConfigChangeInput{
		{Key: "K", Value: "two", Action: store.ConfigChangeSet, FeatureID: "f"},
	}); err != nil {
		t.Fatal(err)
	}
	version, err := s.RollbackTo(ctx, 2, 1, "a", "revert")
	if err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if version != 3 {
		t.Fatalf("rollback version = %d, want 3", version)
	}
	values, _ := s.ListServerConfig(ctx)
	if len(values) != 1 || values[0].Value != "one" {
		t.Fatalf("after rollback values = %+v", values)
	}
	// v2 is untouched; v3 is a distinct revision.
	if _, ok, _ := s.GetRevision(ctx, 2); !ok {
		t.Fatal("revision 2 disappeared")
	}
	if _, ok, _ := s.GetRevision(ctx, 3); !ok {
		t.Fatal("rollback did not create revision 3")
	}
	if revisions, _ := s.ListRevisionsForFeature(ctx, "f", 10); len(revisions) != 3 {
		t.Fatalf("feature revisions = %v, want 3", revisions)
	}
}
