package store

import (
	"context"
	"errors"
	"time"
)

// Configuration Center persistence (see docs/configuration-center.md).
//
// ServerConfigStore is the durable, versioned record of non-secret overrides.
// Secret values never reach it (CFG-012); config_changes stores only SHA-256
// hashes (CFG-013); every applied revision is immutable and a rollback creates
// a new revision (CFG-014).

// ErrConfigVersionConflict is returned when an apply carries an expected
// version that no longer matches the latest applied revision (CFG-016, HTTP 409).
var ErrConfigVersionConflict = errors.New("server config version conflict")

// ErrConfigRevisionNotFound is returned when a requested revision is absent.
var ErrConfigRevisionNotFound = errors.New("server config revision not found")

// ServerConfigValue is one live override row.
type ServerConfigValue struct {
	Key       string
	Value     string
	Version   int64
	UpdatedBy string
	UpdatedAt time.Time
}

// ConfigChangeAction is the effect of one key inside a revision.
type ConfigChangeAction string

const (
	ConfigChangeSet    ConfigChangeAction = "set"
	ConfigChangeDelete ConfigChangeAction = "delete"
)

// ConfigChangeInput is a requested change to one key. The store derives the
// old/new hashes and the resulting snapshot; Value is meaningful only for a
// "set" action.
type ConfigChangeInput struct {
	Key       string
	Value     string
	Action    ConfigChangeAction
	FeatureID string
}

// ConfigChange is a stored per-key change (hashes only, no values).
type ConfigChange struct {
	Version   int64
	FeatureID string
	ConfigKey string
	Action    string
	OldHash   string
	NewHash   string
}

// SecretChange is one audited secret operation. No value is stored; the Vault
// version identifies the write (CFG-031). Action is "secret_set" or
// "secret_delete".
type SecretChange struct {
	Key          string
	FeatureID    string
	Action       string
	VaultVersion int64
}

// ConfigRevision is one immutable applied revision.
type ConfigRevision struct {
	Version   int64
	Snapshot  []byte
	Actor     string
	Reason    string
	CreatedAt time.Time
	AppliedAt time.Time
}

// ServerConfigStore is the persistence contract.
type ServerConfigStore interface {
	// ListServerConfig returns the live override rows, ordered by key.
	ListServerConfig(ctx context.Context) ([]ServerConfigValue, error)
	// CurrentVersion returns the latest applied revision version (0 when none).
	CurrentVersion(ctx context.Context) (int64, error)
	// ApplyRevision validates expectedVersion, then transactionally writes the
	// revision, the per-key changes, and the new live values (CFG-015). A
	// mismatch returns ErrConfigVersionConflict.
	ApplyRevision(ctx context.Context, expectedVersion int64, actor, reason string, changes []ConfigChangeInput) (int64, error)
	// RollbackTo creates a new revision whose values equal targetVersion's
	// snapshot (CFG-014).
	RollbackTo(ctx context.Context, expectedVersion, targetVersion int64, actor, reason string) (int64, error)
	// RecordSecretChange appends a revision whose only changes are audited
	// secret operations (key + Vault version, never a value) and leaves the
	// non-secret live values untouched (CFG-031).
	RecordSecretChange(ctx context.Context, actor, reason string, entries []SecretChange) (int64, error)
	// GetRevision loads one revision.
	GetRevision(ctx context.Context, version int64) (ConfigRevision, bool, error)
	// ListRevisions pages revisions newest-first; hasMore reports another page.
	ListRevisions(ctx context.Context, limit, offset int) ([]ConfigRevision, bool, error)
	// ListChanges returns one revision's per-key changes.
	ListChanges(ctx context.Context, version int64) ([]ConfigChange, error)
	// ListRevisionsForFeature returns revision versions that touched a feature.
	ListRevisionsForFeature(ctx context.Context, featureID string, limit int) ([]int64, error)
	// RecordRestartAck records that a process started at version (the persisted
	// configuration up to and including it has been applied). A Restart change
	// newer than the latest ack keeps its feature "restart pending".
	RecordRestartAck(ctx context.Context, version int64, actor, reason string) error
	// LatestRestartAck returns the highest acknowledged version (0 when none).
	LatestRestartAck(ctx context.Context) (int64, error)
}
