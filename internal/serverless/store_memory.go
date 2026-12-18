package serverless

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"
)

// prepareTTL bounds how long a static bundle stays uploadable after
// /static/prepare, mirroring the CLI's "the upload window expired" guidance.
const (
	prepareTTL = 15 * time.Minute

	memoryStaticMaxBlobs   = 1024
	memoryStaticMaxBytes   = int64(64 << 20)
	memoryStaticMaxBundles = 64
)

// MemoryStore is an in-process Store. State is lost on restart, which is
// acceptable while the feature is opt-in and bootstrapped from config; a
// Postgres-backed Store replaces it without touching the management API.
type MemoryStore struct {
	mu   sync.Mutex
	apps map[string]*appState
	now  func() time.Time
}

type appState struct {
	secret   string
	botID    int64
	revision int64
	modules  map[string]string
	blobs    map[string][]byte
	site     *StaticSite
	prepared map[string]time.Time
	bundles  map[string]preparedBundle
}

// preparedBundle is a static version's manifest and config, remembered from
// /static/prepare so the hosted site can be served after deploy.
type preparedBundle struct {
	manifest map[string]StaticFile
	config   json.RawMessage
}

// NewMemoryStore returns an empty store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{apps: make(map[string]*appState), now: time.Now}
}

// RegisterApp binds an app id to a CLI secret and bot. It is idempotent and
// overwrites any previous binding, so a token can be rotated.
func (s *MemoryStore) RegisterApp(_ context.Context, appID, secret string, botID int64) error {
	if !validAppID(appID) {
		return fmt.Errorf("serverless: invalid app id %q", appID)
	}
	if secret == "" {
		return fmt.Errorf("serverless: empty secret for %s", appID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, ok := s.apps[appID]
	if !ok {
		state = &appState{}
		s.apps[appID] = state
	}
	state.secret = secret
	state.botID = botID
	if state.prepared == nil {
		state.prepared = make(map[string]time.Time)
	}
	return nil
}

// RegisterToken parses a "app<id>:<secret>" token, registers it, and returns the
// resulting app.
func (s *MemoryStore) RegisterToken(token string, botID int64) (App, error) {
	appID, secret, ok := ParseToken(token)
	if !ok {
		return App{}, fmt.Errorf("serverless: invalid token format")
	}
	if err := s.RegisterApp(context.Background(), appID, secret, botID); err != nil {
		return App{}, err
	}
	return App{ID: appID, BotID: botID}, nil
}

// Authenticate implements Store.
func (s *MemoryStore) Authenticate(_ context.Context, token string) (App, bool, error) {
	appID, secret, ok := ParseToken(token)
	if !ok {
		return App{}, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, ok := s.apps[appID]
	if !ok || subtle.ConstantTimeCompare([]byte(state.secret), []byte(secret)) != 1 {
		return App{}, false, nil
	}
	return App{ID: appID, BotID: state.botID}, true, nil
}

// Apps implements Store.
func (s *MemoryStore) Apps(_ context.Context) ([]App, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]App, 0, len(s.apps))
	for id, state := range s.apps {
		out = append(out, App{ID: id, BotID: state.botID})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Snapshot implements Store.
func (s *MemoryStore) Snapshot(_ context.Context, appID string) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, ok := s.apps[appID]
	if !ok {
		return Snapshot{}, ErrAppNotFound
	}
	return state.snapshot(), nil
}

// Deploy implements Store.
func (s *MemoryStore) Deploy(_ context.Context, appID string, in DeployInput) (DeployResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, ok := s.apps[appID]
	if !ok {
		return DeployResult{}, ErrAppNotFound
	}
	if in.ExpectedRevision != nil && *in.ExpectedRevision != state.revision {
		return DeployResult{}, &RevisionMismatchError{Expected: *in.ExpectedRevision, Current: state.revision}
	}

	codeChanged := false
	if in.Manifest != nil {
		next := make(map[string]string, len(*in.Manifest))
		for _, name := range *in.Manifest {
			if !ValidateModuleName(name) {
				return DeployResult{}, fmt.Errorf("serverless: invalid module name %q", name)
			}
			if source, changed := in.ChangedSources[name]; changed {
				next[name] = source
				continue
			}
			existing, present := state.modules[name]
			if !present {
				return DeployResult{}, fmt.Errorf("%w: %s", ErrUnknownModule, name)
			}
			next[name] = existing
		}
		codeChanged = !equalModules(state.modules, next)
		state.modules = next
	}

	staticChanged := false
	if in.Static != nil {
		switch {
		case in.Static.Remove:
			if state.site != nil {
				state.site = nil
				staticChanged = true
			}
		case in.Static.Hash != "":
			if state.site == nil || state.site.Hash != in.Static.Hash {
				state.site = &StaticSite{Hash: in.Static.Hash}
				staticChanged = true
			}
		default:
			return DeployResult{}, fmt.Errorf("serverless: static section must set a hash or false")
		}
	}

	if codeChanged || staticChanged {
		state.revision++
	}

	return DeployResult{
		Revision:         state.revision,
		CanonicalModules: copyModules(state.modules),
		Static:           copySite(state.site),
		StaticIncluded:   in.Static != nil,
	}, nil
}

// PrepareStatic implements Store.
func (s *MemoryStore) PrepareStatic(_ context.Context, appID string, manifest map[string]StaticFile, config json.RawMessage) (StaticPrepare, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, ok := s.apps[appID]
	if !ok {
		return StaticPrepare{}, ErrAppNotFound
	}
	if state.prepared == nil {
		state.prepared = make(map[string]time.Time)
	}
	if state.bundles == nil {
		state.bundles = make(map[string]preparedBundle)
	}
	now := s.now()
	s.pruneStaticBundles(state, now)

	missingSet := make(map[string]struct{})
	for _, file := range manifest {
		if _, present := state.blobs[file.Hash]; !present {
			missingSet[file.Hash] = struct{}{}
		}
	}
	missing := make([]string, 0, len(missingSet))
	for hash := range missingSet {
		missing = append(missing, hash)
	}
	sort.Strings(missing)

	bundle := staticBundleHash(manifest, config)
	if _, exists := state.prepared[bundle]; !exists && len(state.prepared) >= memoryStaticMaxBundles {
		return StaticPrepare{}, fmt.Errorf("serverless: too many prepared static bundles")
	}
	expiry := now.Add(prepareTTL)
	state.prepared[bundle] = expiry
	state.bundles[bundle] = preparedBundle{manifest: copyManifest(manifest), config: config}

	return StaticPrepare{Hash: bundle, Missing: missing, ExpiresAt: expiry.Unix()}, nil
}

// pruneStaticBundles drops expired prepare windows and any bundle metadata that
// is neither currently prepared nor deployed as the active site.
func (s *MemoryStore) pruneStaticBundles(state *appState, now time.Time) {
	for hash, expiry := range state.prepared {
		if !now.Before(expiry) {
			delete(state.prepared, hash)
		}
	}
	for hash := range state.bundles {
		_, prepared := state.prepared[hash]
		deployed := state.site != nil && state.site.Hash == hash
		if !prepared && !deployed {
			delete(state.bundles, hash)
		}
	}
}

// PutBlob implements Store.
func (s *MemoryStore) PutBlob(_ context.Context, appID, hash, bundle string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, ok := s.apps[appID]
	if !ok {
		return ErrAppNotFound
	}
	if bundle == "" {
		return ErrStaticBundleUnavailable
	}
	now := s.now()
	s.pruneStaticBundles(state, now)
	expires, prepared := state.prepared[bundle]
	if !prepared || !now.Before(expires) {
		return ErrStaticBundleUnavailable
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != hash {
		return ErrHashMismatch
	}
	if state.blobs == nil {
		state.blobs = make(map[string][]byte)
	}
	if _, exists := state.blobs[hash]; !exists {
		var total int64
		for _, blob := range state.blobs {
			total += int64(len(blob))
		}
		if len(state.blobs) >= memoryStaticMaxBlobs || total+int64(len(data)) > memoryStaticMaxBytes {
			return fmt.Errorf("serverless: static storage limit exceeded")
		}
	}
	stored := make([]byte, len(data))
	copy(stored, data)
	state.blobs[hash] = stored
	return nil
}

func (s *appState) snapshot() Snapshot {
	return Snapshot{
		Revision:         s.revision,
		CanonicalModules: copyModules(s.modules),
		Static:           copySite(s.site),
	}
}

// StaticBundle implements Store.
func (s *MemoryStore) StaticBundle(_ context.Context, appID string) (StaticBundle, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, ok := s.apps[appID]
	if !ok || state.site == nil {
		return StaticBundle{}, false, nil
	}
	bundle := StaticBundle{Site: *state.site}
	if prepared, ok := state.bundles[state.site.Hash]; ok {
		bundle.Config = prepared.config
		bundle.Manifest = copyManifest(prepared.manifest)
	}
	return bundle, true, nil
}

// StaticBlob implements Store.
func (s *MemoryStore) StaticBlob(_ context.Context, appID, hash string) ([]byte, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, ok := s.apps[appID]
	if !ok {
		return nil, false, nil
	}
	data, ok := state.blobs[hash]
	if !ok {
		return nil, false, nil
	}
	out := make([]byte, len(data))
	copy(out, data)
	return out, true, nil
}

func copyManifest(manifest map[string]StaticFile) map[string]StaticFile {
	out := make(map[string]StaticFile, len(manifest))
	for path, file := range manifest {
		out[path] = file
	}
	return out
}

func copyModules(modules map[string]string) map[string]string {
	out := make(map[string]string, len(modules))
	for name, source := range modules {
		out[name] = source
	}
	return out
}

func copySite(site *StaticSite) *StaticSite {
	if site == nil {
		return nil
	}
	clone := *site
	return &clone
}

func equalModules(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for name, source := range a {
		if other, ok := b[name]; !ok || other != source {
			return false
		}
	}
	return true
}

// staticBundleHash is a deterministic content id for a static version: the file
// manifest plus the serving config, independent of map iteration order.
func staticBundleHash(manifest map[string]StaticFile, config json.RawMessage) string {
	paths := make([]string, 0, len(manifest))
	for path := range manifest {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	h := sha256.New()
	for _, path := range paths {
		file := manifest[path]
		fmt.Fprintf(h, "%s\x00%s\x00%d\n", path, file.Hash, file.Size)
	}
	h.Write([]byte{0})
	h.Write(config)
	return hex.EncodeToString(h.Sum(nil))
}
