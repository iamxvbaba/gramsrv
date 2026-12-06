package serverless

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresStore persists serverless projects in Postgres so modules, revisions
// and static data survive restarts. It is the durable counterpart to
// MemoryStore.
type PostgresStore struct {
	pool *pgxpool.Pool
}

// NewPostgresStore returns a store backed by pool.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

// RegisterApp implements Store.
func (s *PostgresStore) RegisterApp(ctx context.Context, appID, secret string, botID int64) error {
	if !validAppID(appID) {
		return fmt.Errorf("serverless: invalid app id %q", appID)
	}
	if secret == "" {
		return fmt.Errorf("serverless: empty secret for %s", appID)
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO serverless_apps (app_id, bot_id, secret, updated_at)
		VALUES ($1, $2, $3, now())
		ON CONFLICT (app_id) DO UPDATE SET bot_id = EXCLUDED.bot_id, secret = EXCLUDED.secret, updated_at = now()`,
		appID, botID, secret)
	return err
}

// Authenticate implements Store.
func (s *PostgresStore) Authenticate(ctx context.Context, token string) (App, bool, error) {
	appID, secret, ok := ParseToken(token)
	if !ok {
		return App{}, false, nil
	}
	var botID int64
	var stored string
	err := s.pool.QueryRow(ctx, `SELECT bot_id, secret FROM serverless_apps WHERE app_id = $1`, appID).Scan(&botID, &stored)
	if errors.Is(err, pgx.ErrNoRows) {
		return App{}, false, nil
	}
	if err != nil {
		return App{}, false, err
	}
	if subtle.ConstantTimeCompare([]byte(stored), []byte(secret)) != 1 {
		return App{}, false, nil
	}
	return App{ID: appID, BotID: botID}, true, nil
}

// Apps implements Store.
func (s *PostgresStore) Apps(ctx context.Context) ([]App, error) {
	rows, err := s.pool.Query(ctx, `SELECT app_id, bot_id FROM serverless_apps ORDER BY app_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []App
	for rows.Next() {
		var app App
		if err := rows.Scan(&app.ID, &app.BotID); err != nil {
			return nil, err
		}
		out = append(out, app)
	}
	return out, rows.Err()
}

// Snapshot implements Store.
func (s *PostgresStore) Snapshot(ctx context.Context, appID string) (Snapshot, error) {
	var revision int64
	var siteHash *string
	err := s.pool.QueryRow(ctx, `SELECT revision, site_hash FROM serverless_apps WHERE app_id = $1`, appID).Scan(&revision, &siteHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return Snapshot{}, ErrAppNotFound
	}
	if err != nil {
		return Snapshot{}, err
	}
	modules, err := s.modules(ctx, s.pool, appID)
	if err != nil {
		return Snapshot{}, err
	}
	snapshot := Snapshot{Revision: revision, CanonicalModules: modules}
	if siteHash != nil {
		snapshot.Static = &StaticSite{Hash: *siteHash}
	}
	return snapshot, nil
}

// Deploy implements Store.
func (s *PostgresStore) Deploy(ctx context.Context, appID string, in DeployInput) (DeployResult, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return DeployResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var revision int64
	var siteHash *string
	err = tx.QueryRow(ctx, `SELECT revision, site_hash FROM serverless_apps WHERE app_id = $1 FOR UPDATE`, appID).Scan(&revision, &siteHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return DeployResult{}, ErrAppNotFound
	}
	if err != nil {
		return DeployResult{}, err
	}
	if in.ExpectedRevision != nil && *in.ExpectedRevision != revision {
		return DeployResult{}, &RevisionMismatchError{Expected: *in.ExpectedRevision, Current: revision}
	}

	changed := false
	if in.Manifest != nil {
		current, err := s.modules(ctx, tx, appID)
		if err != nil {
			return DeployResult{}, err
		}
		next := make(map[string]string, len(*in.Manifest))
		for _, name := range *in.Manifest {
			if !ValidateModuleName(name) {
				return DeployResult{}, fmt.Errorf("serverless: invalid module name %q", name)
			}
			if source, ok := in.ChangedSources[name]; ok {
				next[name] = source
				continue
			}
			existing, ok := current[name]
			if !ok {
				return DeployResult{}, fmt.Errorf("%w: %s", ErrUnknownModule, name)
			}
			next[name] = existing
		}
		if !equalModules(current, next) {
			changed = true
		}
		if _, err := tx.Exec(ctx, `DELETE FROM serverless_modules WHERE app_id = $1`, appID); err != nil {
			return DeployResult{}, err
		}
		for name, source := range next {
			if _, err := tx.Exec(ctx,
				`INSERT INTO serverless_modules (app_id, name, source) VALUES ($1, $2, $3)`, appID, name, source); err != nil {
				return DeployResult{}, err
			}
		}
	}

	staticIncluded := in.Static != nil
	if in.Static != nil {
		switch {
		case in.Static.Remove:
			if siteHash != nil {
				siteHash = nil
				changed = true
			}
		case in.Static.Hash != "":
			if siteHash == nil || *siteHash != in.Static.Hash {
				hash := in.Static.Hash
				siteHash = &hash
				changed = true
			}
		default:
			return DeployResult{}, fmt.Errorf("serverless: static section must set a hash or false")
		}
	}
	if changed {
		revision++
	}
	if _, err := tx.Exec(ctx,
		`UPDATE serverless_apps SET revision = $2, site_hash = $3, updated_at = now() WHERE app_id = $1`,
		appID, revision, siteHash); err != nil {
		return DeployResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return DeployResult{}, err
	}

	modules, err := s.modules(ctx, s.pool, appID)
	if err != nil {
		return DeployResult{}, err
	}
	result := DeployResult{Revision: revision, CanonicalModules: modules, StaticIncluded: staticIncluded}
	if siteHash != nil {
		result.Static = &StaticSite{Hash: *siteHash}
	}
	return result, nil
}

// PrepareStatic implements Store.
func (s *PostgresStore) PrepareStatic(ctx context.Context, appID string, manifest map[string]StaticFile, config json.RawMessage) (StaticPrepare, error) {
	exists, err := s.appExists(ctx, appID)
	if err != nil {
		return StaticPrepare{}, err
	}
	if !exists {
		return StaticPrepare{}, ErrAppNotFound
	}

	missingSet := make(map[string]struct{})
	for _, file := range manifest {
		var present bool
		if err := s.pool.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM serverless_blobs WHERE app_id = $1 AND hash = $2)`, appID, file.Hash).Scan(&present); err != nil {
			return StaticPrepare{}, err
		}
		if !present {
			missingSet[file.Hash] = struct{}{}
		}
	}
	missing := make([]string, 0, len(missingSet))
	for hash := range missingSet {
		missing = append(missing, hash)
	}
	sort.Strings(missing)

	bundle := staticBundleHash(manifest, config)
	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		return StaticPrepare{}, err
	}
	expiry := time.Now().Add(prepareTTL)
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO serverless_bundles (app_id, hash, manifest, config, expires_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (app_id, hash) DO UPDATE SET manifest = EXCLUDED.manifest, config = EXCLUDED.config, expires_at = EXCLUDED.expires_at`,
		appID, bundle, manifestJSON, config, expiry); err != nil {
		return StaticPrepare{}, err
	}
	return StaticPrepare{Hash: bundle, Missing: missing, ExpiresAt: expiry.Unix()}, nil
}

// PutBlob implements Store.
func (s *PostgresStore) PutBlob(ctx context.Context, appID, hash, bundle string, data []byte) error {
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != hash {
		return ErrHashMismatch
	}
	var expiresAt time.Time
	err := s.pool.QueryRow(ctx,
		`SELECT expires_at FROM serverless_bundles WHERE app_id = $1 AND hash = $2`, appID, bundle).Scan(&expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrStaticBundleUnavailable
	}
	if err != nil {
		return err
	}
	if time.Now().After(expiresAt) {
		return ErrStaticBundleUnavailable
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO serverless_blobs (app_id, hash, data) VALUES ($1, $2, $3)
		ON CONFLICT (app_id, hash) DO UPDATE SET data = EXCLUDED.data`, appID, hash, data)
	return err
}

// StaticBundle implements Store.
func (s *PostgresStore) StaticBundle(ctx context.Context, appID string) (StaticBundle, bool, error) {
	var siteHash *string
	err := s.pool.QueryRow(ctx, `SELECT site_hash FROM serverless_apps WHERE app_id = $1`, appID).Scan(&siteHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return StaticBundle{}, false, nil
	}
	if err != nil {
		return StaticBundle{}, false, err
	}
	if siteHash == nil {
		return StaticBundle{}, false, nil
	}
	bundle := StaticBundle{Site: StaticSite{Hash: *siteHash}}
	var manifestJSON []byte
	var config []byte
	err = s.pool.QueryRow(ctx,
		`SELECT manifest, config FROM serverless_bundles WHERE app_id = $1 AND hash = $2`, appID, *siteHash).Scan(&manifestJSON, &config)
	if errors.Is(err, pgx.ErrNoRows) {
		return bundle, true, nil
	}
	if err != nil {
		return StaticBundle{}, false, err
	}
	if err := json.Unmarshal(manifestJSON, &bundle.Manifest); err != nil {
		return StaticBundle{}, false, err
	}
	bundle.Config = append(json.RawMessage(nil), config...)
	return bundle, true, nil
}

// StaticBlob implements Store.
func (s *PostgresStore) StaticBlob(ctx context.Context, appID, hash string) ([]byte, bool, error) {
	var data []byte
	err := s.pool.QueryRow(ctx,
		`SELECT data FROM serverless_blobs WHERE app_id = $1 AND hash = $2`, appID, hash).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

func (s *PostgresStore) appExists(ctx context.Context, appID string) (bool, error) {
	var exists bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM serverless_apps WHERE app_id = $1)`, appID).Scan(&exists)
	return exists, err
}

func (s *PostgresStore) modules(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, appID string) (map[string]string, error) {
	rows, err := q.Query(ctx, `SELECT name, source FROM serverless_modules WHERE app_id = $1`, appID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var name, source string
		if err := rows.Scan(&name, &source); err != nil {
			return nil, err
		}
		out[name] = source
	}
	return out, rows.Err()
}

var _ Store = (*PostgresStore)(nil)
