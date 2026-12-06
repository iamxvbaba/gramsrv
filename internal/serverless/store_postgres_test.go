package serverless

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"telesrv/internal/store/postgres"
)

func TestPostgresStoreRoundTrip(t *testing.T) {
	dsn := os.Getenv("TELESRV_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set TELESRV_TEST_POSTGRES_DSN to run this Postgres integration test")
	}
	if !strings.Contains(strings.ToLower(dsn), "test") {
		t.Fatalf("TELESRV_TEST_POSTGRES_DSN must name a dedicated test database")
	}
	ctx := context.Background()
	if err := postgres.Migrate(dsn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	pool, err := postgres.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(pool.Close)

	store := NewPostgresStore(pool)
	appID := fmt.Sprintf("app%d", time.Now().UnixNano())
	t.Cleanup(func() {
		cleanupCtx := context.Background()
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM serverless_blobs WHERE app_id = $1`, appID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM serverless_bundles WHERE app_id = $1`, appID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM serverless_modules WHERE app_id = $1`, appID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM serverless_apps WHERE app_id = $1`, appID)
	})

	if err := store.RegisterApp(ctx, appID, "sekret", 5); err != nil {
		t.Fatalf("RegisterApp: %v", err)
	}
	app, ok, err := store.Authenticate(ctx, appID+":sekret")
	if err != nil || !ok || app.BotID != 5 {
		t.Fatalf("Authenticate = %+v ok=%v err=%v", app, ok, err)
	}
	if apps, err := store.Apps(ctx); err != nil || len(apps) == 0 {
		t.Fatalf("Apps = %v err=%v", apps, err)
	}

	manifest := []string{"handlers/message", "schema"}
	result, err := store.Deploy(ctx, appID, DeployInput{
		Manifest:       &manifest,
		ChangedSources: map[string]string{"handlers/message": "code", "schema": "schema"},
	})
	if err != nil || result.Revision != 1 {
		t.Fatalf("Deploy = %+v err=%v", result, err)
	}

	zero := int64(0)
	if _, err := store.Deploy(ctx, appID, DeployInput{Manifest: &[]string{"schema"}, ExpectedRevision: &zero}); err == nil {
		t.Fatal("stale expected_revision should conflict")
	} else if _, ok := err.(*RevisionMismatchError); !ok {
		t.Fatalf("err = %T %v, want RevisionMismatchError", err, err)
	}

	snapshot, err := store.Snapshot(ctx, appID)
	if err != nil || snapshot.Revision != 1 || snapshot.CanonicalModules["schema"] != "schema" {
		t.Fatalf("Snapshot = %+v err=%v", snapshot, err)
	}

	content := []byte("<html>hi</html>")
	sum := sha256.Sum256(content)
	hash := hex.EncodeToString(sum[:])
	prepared, err := store.PrepareStatic(ctx, appID, map[string]StaticFile{
		"index.html": {Hash: hash, Size: int64(len(content))},
	}, json.RawMessage(`{"spa":true}`))
	if err != nil || len(prepared.Missing) != 1 {
		t.Fatalf("PrepareStatic = %+v err=%v", prepared, err)
	}
	if err := store.PutBlob(ctx, appID, hash, prepared.Hash, content); err != nil {
		t.Fatalf("PutBlob: %v", err)
	}
	if err := store.PutBlob(ctx, appID, hash, "unprepared", content); err != ErrStaticBundleUnavailable {
		t.Fatalf("PutBlob unprepared bundle err = %v", err)
	}
	if _, err := store.Deploy(ctx, appID, DeployInput{Static: &StaticRequest{Hash: prepared.Hash}}); err != nil {
		t.Fatalf("Deploy static: %v", err)
	}

	bundle, found, err := store.StaticBundle(ctx, appID)
	if err != nil || !found || len(bundle.Manifest) != 1 {
		t.Fatalf("StaticBundle = %+v found=%v err=%v", bundle, found, err)
	}
	blob, found, err := store.StaticBlob(ctx, appID, hash)
	if err != nil || !found || string(blob) != string(content) {
		t.Fatalf("StaticBlob = %q found=%v err=%v", blob, found, err)
	}
}
