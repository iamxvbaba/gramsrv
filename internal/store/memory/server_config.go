package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strconv"
	"sync"
	"time"

	"telesrv/internal/store"
)

// ServerConfigStore is the in-memory store.ServerConfigStore: a test double and
// local-development fallback with the same versioning, optimistic concurrency
// and hash-only change log as the PostgreSQL implementation.
type ServerConfigStore struct {
	mu         sync.Mutex
	version    int64
	values     map[string]string
	revisions  []store.ConfigRevision
	changes    map[int64][]store.ConfigChange
	featureOf  func(key string) string
	ackVersion int64
}

// NewServerConfigStore returns an empty in-memory config store. featureOf
// attributes a rollback-derived change to its owning feature; it may be nil.
func NewServerConfigStore(featureOf func(key string) string) *ServerConfigStore {
	if featureOf == nil {
		featureOf = func(string) string { return "" }
	}
	return &ServerConfigStore{values: map[string]string{}, changes: map[int64][]store.ConfigChange{}, featureOf: featureOf}
}

func (s *ServerConfigStore) ListServerConfig(context.Context) ([]store.ServerConfigValue, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]store.ServerConfigValue, 0, len(s.values))
	for k, v := range s.values {
		out = append(out, store.ServerConfigValue{Key: k, Value: v, Version: s.version})
	}
	sortServerConfigValues(out)
	return out, nil
}

func (s *ServerConfigStore) CurrentVersion(context.Context) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.version, nil
}

func (s *ServerConfigStore) ApplyRevision(_ context.Context, expectedVersion int64, actor, reason string, changes []store.ConfigChangeInput) (int64, error) {
	return s.apply(expectedVersion, actor, reason, func(current map[string]string) (map[string]string, []store.ConfigChangeInput) {
		desired := cloneStringMap(current)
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

func (s *ServerConfigStore) RollbackTo(_ context.Context, expectedVersion, targetVersion int64, actor, reason string) (int64, error) {
	s.mu.Lock()
	target, ok := s.revisionLocked(targetVersion)
	var desired map[string]string
	if ok {
		_ = json.Unmarshal(target.Snapshot, &desired)
	}
	s.mu.Unlock()
	if !ok {
		return 0, store.ErrConfigRevisionNotFound
	}
	if desired == nil {
		desired = map[string]string{}
	}
	return s.apply(expectedVersion, actor, reason, func(current map[string]string) (map[string]string, []store.ConfigChangeInput) {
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

func (s *ServerConfigStore) apply(expectedVersion int64, actor, reason string, mutate func(map[string]string) (map[string]string, []store.ConfigChangeInput)) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.version != expectedVersion {
		return 0, store.ErrConfigVersionConflict
	}
	current := cloneStringMap(s.values)
	desired, changes := mutate(current)
	s.version++
	version := s.version
	s.values = cloneStringMap(desired)

	var stored []store.ConfigChange
	for _, ch := range changes {
		oldVal, oldPresent := current[ch.Key]
		var newHash string
		if ch.Action != store.ConfigChangeDelete {
			newHash = hashConfigValue(ch.Value)
		}
		oldHash := ""
		if oldPresent {
			oldHash = hashConfigValue(oldVal)
		}
		stored = append(stored, store.ConfigChange{
			Version: version, FeatureID: ch.FeatureID, ConfigKey: ch.Key,
			Action: string(ch.Action), OldHash: oldHash, NewHash: newHash,
		})
	}
	sortConfigChanges(stored)
	s.changes[version] = stored

	snapshot, _ := json.Marshal(desired)
	now := time.Now().UTC()
	s.revisions = append(s.revisions, store.ConfigRevision{
		Version: version, Snapshot: snapshot, Actor: actor, Reason: reason, CreatedAt: now,
	})
	return version, nil
}

func (s *ServerConfigStore) GetRevision(_ context.Context, version int64) (store.ConfigRevision, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rev, ok := s.revisionLocked(version)
	return rev, ok, nil
}

// RecordSecretChange appends a revision recording secret operations (key +
// Vault version only) and leaves the live values untouched.
func (s *ServerConfigStore) RecordSecretChange(_ context.Context, actor, reason string, entries []store.SecretChange) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.version++
	version := s.version
	var stored []store.ConfigChange
	for _, e := range entries {
		stored = append(stored, store.ConfigChange{
			Version: version, FeatureID: e.FeatureID, ConfigKey: e.Key,
			Action: e.Action, NewHash: strconv.FormatInt(e.VaultVersion, 10),
		})
	}
	sortConfigChanges(stored)
	s.changes[version] = stored
	snapshot, _ := json.Marshal(cloneStringMap(s.values))
	now := time.Now().UTC()
	s.revisions = append(s.revisions, store.ConfigRevision{
		Version: version, Snapshot: snapshot, Actor: actor, Reason: reason, CreatedAt: now,
	})
	return version, nil
}

func (s *ServerConfigStore) ListRevisions(_ context.Context, limit, offset int) ([]store.ConfigRevision, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]store.ConfigRevision, 0, limit)
	// Newest first.
	for i := len(s.revisions) - 1 - offset; i >= 0 && len(out) < limit+1; i-- {
		out = append(out, s.revisions[i])
	}
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
	}
	return out, hasMore, nil
}

func (s *ServerConfigStore) ListChanges(_ context.Context, version int64) ([]store.ConfigChange, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]store.ConfigChange(nil), s.changes[version]...), nil
}

func (s *ServerConfigStore) ListRevisionsForFeature(_ context.Context, featureID string, limit int) ([]int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []int64
	for i := len(s.revisions) - 1; i >= 0 && len(out) < limit; i-- {
		for _, ch := range s.changes[s.revisions[i].Version] {
			if ch.FeatureID == featureID {
				out = append(out, s.revisions[i].Version)
				break
			}
		}
	}
	return out, nil
}

func (s *ServerConfigStore) RecordRestartAck(_ context.Context, version int64, _ string, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if version > s.ackVersion {
		s.ackVersion = version
	}
	now := time.Now().UTC()
	for i := range s.revisions {
		if s.revisions[i].Version <= version && s.revisions[i].AppliedAt.IsZero() {
			s.revisions[i].AppliedAt = now
		}
	}
	return nil
}

func (s *ServerConfigStore) LatestRestartAck(context.Context) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ackVersion, nil
}

func (s *ServerConfigStore) revisionLocked(version int64) (store.ConfigRevision, bool) {
	for _, r := range s.revisions {
		if r.Version == version {
			return r, true
		}
	}
	return store.ConfigRevision{}, false
}

func cloneStringMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func hashConfigValue(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func sortServerConfigValues(values []store.ServerConfigValue) {
	sort.Slice(values, func(i, j int) bool { return values[i].Key < values[j].Key })
}

func sortConfigChanges(changes []store.ConfigChange) {
	sort.Slice(changes, func(i, j int) bool { return changes[i].ConfigKey < changes[j].ConfigKey })
}
