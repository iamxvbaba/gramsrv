package postgres

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"telesrv/internal/domain"
)

func TestBlobStorageAdvisoryLock(t *testing.T) {
	dsn := os.Getenv("TELESRV_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set TELESRV_TEST_POSTGRES_DSN to run postgres integration test")
	}
	ctx := context.Background()
	runtimeLock, err := AcquireBlobRuntimeLock(ctx, dsn)
	if err != nil {
		t.Fatalf("acquire runtime lock: %v", err)
	}
	if _, err := AcquireBlobMigrationLock(ctx, dsn); err == nil {
		t.Fatal("exclusive migration lock acquired while runtime shared lock was held")
	}
	if err := runtimeLock.Close(); err != nil {
		t.Fatalf("close runtime lock: %v", err)
	}
	migrationLock, err := AcquireBlobMigrationLock(ctx, dsn)
	if err != nil {
		t.Fatalf("acquire migration lock after runtime stopped: %v", err)
	}
	if err := migrationLock.Close(); err != nil {
		t.Fatalf("close migration lock: %v", err)
	}
}

func TestBlobMigrationMetadataRoundTrip(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	media := NewMediaStore(pool)
	uniqueBefore, err := media.UniqueFileBlobBytes(ctx, domain.MediaBackendLocalFS)
	if err != nil {
		t.Fatalf("unique blob bytes before insert: %v", err)
	}
	suffix := time.Now().UnixNano()
	first := postgresTestBlob("blob-migration:first:"+time.Unix(0, suffix).Format("150405.000000000"), "shared-migration", 4096, "application/octet-stream")
	second := first
	second.LocationKey = "blob-migration:second:" + time.Unix(0, suffix).Format("150405.000000000")
	for _, blob := range []domain.FileBlob{first, second} {
		if err := media.PutFileBlob(ctx, blob); err != nil {
			t.Fatalf("put %s: %v", blob.LocationKey, err)
		}
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM file_blobs WHERE location_key = ANY($1::text[])", []string{first.LocationKey, second.LocationKey})
	})

	counts, err := media.FileBlobBackendCounts(ctx)
	if err != nil || counts[domain.MediaBackendLocalFS] < 2 {
		t.Fatalf("backend counts=%v err=%v", counts, err)
	}
	uniqueBytes, err := media.UniqueFileBlobBytes(ctx, domain.MediaBackendLocalFS)
	if err != nil {
		t.Fatalf("unique blob bytes: %v", err)
	}
	if uniqueBytes-uniqueBefore != first.Size {
		t.Fatalf("unique blob byte delta=%d, want shared object counted once as %d", uniqueBytes-uniqueBefore, first.Size)
	}
	objects, err := media.ListBlobMigrationObjects(ctx, domain.MediaBackendLocalFS, first.ObjectKey[:len(first.ObjectKey)-1], 10)
	if err != nil {
		t.Fatalf("list migration objects: %v", err)
	}
	var found *BlobMigrationObject
	for i := range objects {
		if objects[i].ObjectKey == first.ObjectKey {
			found = &objects[i]
			break
		}
	}
	if found == nil || found.LocationRows != 2 || found.Size != first.Size {
		t.Fatalf("migration object=%+v", found)
	}
	if err := media.MoveFileBlobBackendForObject(
		ctx, domain.MediaBackendLocalFS, domain.MediaBackendS3,
		found.ObjectKey, found.LocationRows,
	); err != nil {
		t.Fatalf("move backend: %v", err)
	}
	for _, key := range []string{first.LocationKey, second.LocationKey} {
		blob, ok, err := media.GetFileBlob(ctx, key)
		if err != nil || !ok || blob.Backend != domain.MediaBackendS3 {
			t.Fatalf("get %s backend=%q ok=%v err=%v", key, blob.Backend, ok, err)
		}
	}
}

// The storage orphan report and purge lean on these two queries: the full set of
// referenced object keys, and a per-key reference count used immediately before
// a delete.
func TestMediaStoreFileBlobReferenceQueries(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	media := NewMediaStore(pool)
	suffix := time.Now().UnixNano()
	blob := postgresTestBlob("blob-reference:"+time.Unix(0, suffix).Format("150405.000000000"), "shared-reference", 512, "application/octet-stream")
	if err := media.PutFileBlob(ctx, blob); err != nil {
		t.Fatalf("put blob: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM file_blobs WHERE location_key = $1", blob.LocationKey)
	})

	keys, err := media.ListFileBlobObjectKeys(ctx, domain.MediaBackendLocalFS)
	if err != nil {
		t.Fatalf("ListFileBlobObjectKeys: %v", err)
	}
	found := false
	for _, key := range keys {
		if key == blob.ObjectKey {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("referenced object key %s missing from list", blob.ObjectKey)
	}

	refs, err := media.CountFileBlobReferences(ctx, domain.MediaBackendLocalFS, blob.ObjectKey)
	if err != nil || refs != 1 {
		t.Fatalf("CountFileBlobReferences=%d err=%v, want 1", refs, err)
	}
	unreferenced, err := media.CountFileBlobReferences(ctx, domain.MediaBackendLocalFS, strings.Repeat("0", 64))
	if err != nil || unreferenced != 0 {
		t.Fatalf("unreferenced count=%d err=%v, want 0", unreferenced, err)
	}
}
