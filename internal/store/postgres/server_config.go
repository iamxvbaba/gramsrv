package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"telesrv/internal/store"
	"telesrv/internal/store/postgres/sqlcgen"
)

// serverConfigLockKey is the advisory-lock key that serializes config applies
// across instances (ASCII "SRVCFG01"). See ApplyRevision.
const serverConfigLockKey = int64(0x5352564346473031)

// ServerConfigStore implements store.ServerConfigStore with PostgreSQL.
type ServerConfigStore struct {
	pool      *pgxpool.Pool
	featureOf func(key string) string
}

// NewServerConfigStore creates a config store over the shared pool. featureOf
// attributes a rollback-derived change to its owning feature (CFG-015); it may
// be nil, in which case such changes carry an empty feature id.
func NewServerConfigStore(pool *pgxpool.Pool, featureOf func(key string) string) *ServerConfigStore {
	if featureOf == nil {
		featureOf = func(string) string { return "" }
	}
	return &ServerConfigStore{pool: pool, featureOf: featureOf}
}

func (s *ServerConfigStore) ListServerConfig(ctx context.Context) ([]store.ServerConfigValue, error) {
	rows, err := sqlcgen.New(s.pool).ListServerConfig(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]store.ServerConfigValue, 0, len(rows))
	for _, r := range rows {
		out = append(out, store.ServerConfigValue{
			Key: r.Key, Value: r.Value, Version: r.Version, UpdatedBy: r.UpdatedBy, UpdatedAt: r.UpdatedAt.Time,
		})
	}
	return out, nil
}

func (s *ServerConfigStore) CurrentVersion(ctx context.Context) (int64, error) {
	return sqlcgen.New(s.pool).CurrentServerConfigVersion(ctx)
}

// apply runs the whole apply inside one transaction: advisory lock, optimistic
// version check, revision insert, change rows, live-value writes, commit. The
// mutate callback turns the current live map into (desired, changes) so the
// snapshot and the diff always agree.
func (s *ServerConfigStore) apply(
	ctx context.Context, expectedVersion int64, actor, reason string,
	mutate func(current map[string]string) (map[string]string, []store.ConfigChangeInput),
) (int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := sqlcgen.New(tx)
	if err := q.LockServerConfig(ctx, serverConfigLockKey); err != nil {
		return 0, err
	}
	current, err := q.CurrentServerConfigVersion(ctx)
	if err != nil {
		return 0, err
	}
	if current != expectedVersion {
		return 0, store.ErrConfigVersionConflict
	}

	liveRows, err := q.ListServerConfig(ctx)
	if err != nil {
		return 0, err
	}
	live := make(map[string]string, len(liveRows))
	for _, r := range liveRows {
		live[r.Key] = r.Value
	}
	desired, changes := mutate(live)

	version, err := q.NextServerConfigVersion(ctx)
	if err != nil {
		return 0, err
	}
	snapshot, err := json.Marshal(desired)
	if err != nil {
		return 0, err
	}
	if err := q.InsertConfigRevision(ctx, sqlcgen.InsertConfigRevisionParams{
		Version: version, Snapshot: snapshot, Actor: actor, Reason: reason,
	}); err != nil {
		return 0, err
	}
	for _, ch := range changes {
		oldVal, oldPresent := live[ch.Key]
		var newHash *string
		switch ch.Action {
		case store.ConfigChangeDelete:
			if err := q.DeleteServerConfig(ctx, ch.Key); err != nil {
				return 0, err
			}
		default: // set
			if err := q.UpsertServerConfig(ctx, sqlcgen.UpsertServerConfigParams{
				Key: ch.Key, Value: ch.Value, Version: version, UpdatedBy: actor,
			}); err != nil {
				return 0, err
			}
			newHash = hashValue(ch.Value, true)
		}
		if err := q.InsertConfigChange(ctx, sqlcgen.InsertConfigChangeParams{
			Version: version, FeatureID: ch.FeatureID, ConfigKey: ch.Key, Action: string(ch.Action),
			OldHash: hashValue(oldVal, oldPresent), NewHash: newHash,
		}); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return version, nil
}

func (s *ServerConfigStore) ApplyRevision(ctx context.Context, expectedVersion int64, actor, reason string, changes []store.ConfigChangeInput) (int64, error) {
	return s.apply(ctx, expectedVersion, actor, reason, func(current map[string]string) (map[string]string, []store.ConfigChangeInput) {
		desired := make(map[string]string, len(current)+len(changes))
		for k, v := range current {
			desired[k] = v
		}
		for _, ch := range changes {
			if ch.Action == store.ConfigChangeDelete {
				delete(desired, ch.Key)
			} else {
				desired[ch.Key] = ch.Value
			}
		}
		return desired, changes
	})
}

func (s *ServerConfigStore) RollbackTo(ctx context.Context, expectedVersion, targetVersion int64, actor, reason string) (int64, error) {
	// Read the target snapshot outside the apply transaction: it is immutable,
	// so this cannot race with a concurrent apply.
	target, ok, err := s.GetRevision(ctx, targetVersion)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, store.ErrConfigRevisionNotFound
	}
	var desired map[string]string
	if err := json.Unmarshal(target.Snapshot, &desired); err != nil {
		return 0, err
	}
	if desired == nil {
		desired = map[string]string{}
	}
	return s.apply(ctx, expectedVersion, actor, reason, func(current map[string]string) (map[string]string, []store.ConfigChangeInput) {
		var changes []store.ConfigChangeInput
		for k, v := range desired {
			if cur, present := current[k]; !present || cur != v {
				changes = append(changes, store.ConfigChangeInput{Key: k, Value: v, Action: store.ConfigChangeSet, FeatureID: s.featureOf(k)})
			}
		}
		for k := range current {
			if _, present := desired[k]; !present {
				changes = append(changes, store.ConfigChangeInput{Key: k, Action: store.ConfigChangeDelete, FeatureID: s.featureOf(k)})
			}
		}
		return desired, changes
	})
}

func (s *ServerConfigStore) GetRevision(ctx context.Context, version int64) (store.ConfigRevision, bool, error) {
	row, err := sqlcgen.New(s.pool).GetConfigRevision(ctx, version)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.ConfigRevision{}, false, nil
	}
	if err != nil {
		return store.ConfigRevision{}, false, err
	}
	return toStoreRevision(row), true, nil
}

// RecordSecretChange appends a revision that records secret operations (key +
// Vault version only) without touching the non-secret live values.
func (s *ServerConfigStore) RecordSecretChange(ctx context.Context, actor, reason string, entries []store.SecretChange) (int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlcgen.New(tx)
	if err := q.LockServerConfig(ctx, serverConfigLockKey); err != nil {
		return 0, err
	}
	liveRows, err := q.ListServerConfig(ctx)
	if err != nil {
		return 0, err
	}
	live := make(map[string]string, len(liveRows))
	for _, r := range liveRows {
		live[r.Key] = r.Value
	}
	version, err := q.NextServerConfigVersion(ctx)
	if err != nil {
		return 0, err
	}
	snapshot, err := json.Marshal(live)
	if err != nil {
		return 0, err
	}
	if err := q.InsertConfigRevision(ctx, sqlcgen.InsertConfigRevisionParams{
		Version: version, Snapshot: snapshot, Actor: actor, Reason: reason,
	}); err != nil {
		return 0, err
	}
	for _, e := range entries {
		vaultVersion := strconv.FormatInt(e.VaultVersion, 10)
		if err := q.InsertConfigChange(ctx, sqlcgen.InsertConfigChangeParams{
			Version: version, FeatureID: e.FeatureID, ConfigKey: e.Key, Action: e.Action,
			OldHash: nil, NewHash: &vaultVersion,
		}); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return version, nil
}

func (s *ServerConfigStore) ListRevisions(ctx context.Context, limit, offset int) ([]store.ConfigRevision, bool, error) {
	rows, err := sqlcgen.New(s.pool).ListConfigRevisions(ctx, sqlcgen.ListConfigRevisionsParams{
		Limit: int32(limit + 1), Offset: int32(offset),
	})
	if err != nil {
		return nil, false, err
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	out := make([]store.ConfigRevision, 0, len(rows))
	for _, r := range rows {
		out = append(out, toStoreRevision(r))
	}
	return out, hasMore, nil
}

func (s *ServerConfigStore) ListChanges(ctx context.Context, version int64) ([]store.ConfigChange, error) {
	rows, err := sqlcgen.New(s.pool).ListConfigChangesByVersion(ctx, version)
	if err != nil {
		return nil, err
	}
	out := make([]store.ConfigChange, 0, len(rows))
	for _, r := range rows {
		ch := store.ConfigChange{Version: r.Version, FeatureID: r.FeatureID, ConfigKey: r.ConfigKey, Action: r.Action}
		if r.OldHash != nil {
			ch.OldHash = *r.OldHash
		}
		if r.NewHash != nil {
			ch.NewHash = *r.NewHash
		}
		out = append(out, ch)
	}
	return out, nil
}

func (s *ServerConfigStore) ListRevisionsForFeature(ctx context.Context, featureID string, limit int) ([]int64, error) {
	return sqlcgen.New(s.pool).ListConfigRevisionsForFeature(ctx, sqlcgen.ListConfigRevisionsForFeatureParams{
		FeatureID: featureID, Limit: int32(limit),
	})
}

func (s *ServerConfigStore) RecordRestartAck(ctx context.Context, version int64, actor, reason string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlcgen.New(tx)
	if err := q.InsertRestartAck(ctx, sqlcgen.InsertRestartAckParams{
		Version: version, Actor: actor, Reason: reason,
	}); err != nil {
		return err
	}
	if err := q.MarkConfigRevisionsApplied(ctx, version); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *ServerConfigStore) LatestRestartAck(ctx context.Context) (int64, error) {
	return sqlcgen.New(s.pool).LatestRestartAckVersion(ctx)
}

func toStoreRevision(r sqlcgen.ConfigRevision) store.ConfigRevision {
	rev := store.ConfigRevision{
		Version: r.Version, Snapshot: r.Snapshot, Actor: r.Actor, Reason: r.Reason, CreatedAt: r.CreatedAt.Time,
	}
	if r.AppliedAt.Valid {
		rev.AppliedAt = r.AppliedAt.Time
	}
	return rev
}

// hashValue returns the SHA-256 hex of a value, or nil when absent. Only the
// hash is persisted in config_changes (CFG-013).
func hashValue(value string, present bool) *string {
	if !present {
		return nil
	}
	sum := sha256.Sum256([]byte(value))
	hexed := hex.EncodeToString(sum[:])
	return &hexed
}
