package files

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"telesrv/internal/domain"
)

func TestObjectKeyFromBlobPath(t *testing.T) {
	cases := []struct {
		rel string
		key string
		ok  bool
	}{
		{"ab/cd/abcdef012345", "abcdef012345", true},
		{"_/short", "short", true},
		{"_tmp/blob-1.tmp", "", false},
		{"upload_parts/1/2/000001-x.part", "", false},
		{"ab/cd/ffffffff", "", false}, // shard does not match key
		{"ab/cd", "", false},
		{"abc", "", false},
	}
	for _, tc := range cases {
		key, ok := objectKeyFromBlobPath(tc.rel)
		if key != tc.key || ok != tc.ok {
			t.Fatalf("objectKeyFromBlobPath(%q)=(%q,%v), want (%q,%v)", tc.rel, key, ok, tc.key, tc.ok)
		}
	}
}

func TestLocalFSMaintenanceRoundTrip(t *testing.T) {
	root := t.TempDir()
	fs, err := NewLocalFS(root)
	if err != nil {
		t.Fatalf("NewLocalFS: %v", err)
	}
	ctx := context.Background()

	keyA, err := fs.Put(ctx, []byte("first object"))
	if err != nil {
		t.Fatalf("put A: %v", err)
	}
	keyB, err := fs.Put(ctx, []byte("a longer second object"))
	if err != nil {
		t.Fatalf("put B: %v", err)
	}

	keys, err := fs.ListObjectKeys(ctx)
	if err != nil {
		t.Fatalf("ListObjectKeys: %v", err)
	}
	if len(keys) != 2 {
		t.Fatalf("keys=%v, want 2", keys)
	}

	size, _, err := fs.StatObject(ctx, keyB)
	if err != nil {
		t.Fatalf("StatObject: %v", err)
	}
	if want := int64(len("a longer second object")); size != want {
		t.Fatalf("size=%d, want %d", size, want)
	}

	if err := fs.DeleteObject(ctx, keyA); err != nil {
		t.Fatalf("DeleteObject: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, keyA[:2], keyA[2:4], keyA)); !os.IsNotExist(err) {
		t.Fatalf("object A still present after delete: %v", err)
	}
	keys, err = fs.ListObjectKeys(ctx)
	if err != nil {
		t.Fatalf("ListObjectKeys after delete: %v", err)
	}
	if len(keys) != 1 || keys[0] != keyB {
		t.Fatalf("keys after delete=%v, want [%s]", keys, keyB)
	}

	// Deleting a missing object is not an error: a re-check race may have
	// already removed it.
	if err := fs.DeleteObject(ctx, keyA); err != nil {
		t.Fatalf("DeleteObject on missing key: %v", err)
	}
}

// A maintenance key is taken from an admin request, so it must not be able to
// point outside the blob root. Regression for the path-traversal report.
func TestLocalFSMaintenanceRejectsTraversalKeys(t *testing.T) {
	root := t.TempDir()
	fs, err := NewLocalFS(root)
	if err != nil {
		t.Fatalf("NewLocalFS: %v", err)
	}
	ctx := context.Background()

	victim := filepath.Join(root, "..", "victim.txt")
	if err := os.WriteFile(victim, []byte("do not delete"), 0o644); err != nil {
		t.Fatalf("write victim: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(victim) })

	for _, key := range []string{"../victim.txt", "..\\victim.txt", "/etc/passwd", "doc:1:0", ""} {
		if _, _, err := fs.StatObject(ctx, key); err == nil {
			t.Fatalf("StatObject(%q) succeeded, want rejection", key)
		}
		if err := fs.DeleteObject(ctx, key); err == nil {
			t.Fatalf("DeleteObject(%q) succeeded, want rejection", key)
		}
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("victim file was deleted through a traversal key: %v", err)
	}
}

// The staging trees must never be reported as reclaimable objects.
func TestLocalFSListObjectKeysIgnoresStaging(t *testing.T) {
	root := t.TempDir()
	fs, err := NewLocalFS(root)
	if err != nil {
		t.Fatalf("NewLocalFS: %v", err)
	}
	if _, err := fs.Put(context.Background(), []byte("real")); err != nil {
		t.Fatalf("put: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "upload_parts", "1"), 0o755); err != nil {
		t.Fatalf("mkdir upload_parts: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "upload_parts", "1", "000001-x.part"), []byte("part"), 0o644); err != nil {
		t.Fatalf("write part: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "_tmp"), 0o755); err != nil {
		t.Fatalf("mkdir _tmp: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "_tmp", "blob.tmp"), []byte("tmp"), 0o644); err != nil {
		t.Fatalf("write tmp: %v", err)
	}
	keys, err := fs.ListObjectKeys(context.Background())
	if err != nil {
		t.Fatalf("ListObjectKeys: %v", err)
	}
	if len(keys) != 1 {
		t.Fatalf("keys=%v, want only the real object", keys)
	}
}

// maintenanceMediaStore supplies the file_blobs reference set for the orphan
// report and purge without PostgreSQL.
type maintenanceMediaStore struct {
	*fakeMediaStore
	referenced map[string]bool
}

func (m *maintenanceMediaStore) ListFileBlobObjectKeys(context.Context, domain.MediaBackend) ([]string, error) {
	keys := make([]string, 0, len(m.referenced))
	for key := range m.referenced {
		keys = append(keys, key)
	}
	return keys, nil
}

func (m *maintenanceMediaStore) CountFileBlobReferences(_ context.Context, _ domain.MediaBackend, key string) (int64, error) {
	if m.referenced[key] {
		return 1, nil
	}
	return 0, nil
}

// Objects younger than the purge floor may still be mid-upload, so neither the
// report nor the purge may treat them as reclaimable.
func TestOrphanReportAndPurgeRespectMinAge(t *testing.T) {
	ctx := context.Background()
	blobs, err := NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalFS: %v", err)
	}
	oldKey, err := blobs.Put(ctx, []byte("old orphan"))
	if err != nil {
		t.Fatalf("put old: %v", err)
	}
	youngKey, err := blobs.Put(ctx, []byte("young orphan"))
	if err != nil {
		t.Fatalf("put young: %v", err)
	}
	oldPath := filepath.Join(blobs.root, oldKey[:2], oldKey[2:4], oldKey)
	twoHoursAgo := time.Now().Add(-2 * orphanPurgeMinAge)
	if err := os.Chtimes(oldPath, twoHoursAgo, twoHoursAgo); err != nil {
		t.Fatalf("backdate: %v", err)
	}

	media := &maintenanceMediaStore{fakeMediaStore: newFakeMediaStore(), referenced: map[string]bool{}}
	service := NewService(media, blobs, 2)

	report, err := service.StorageOrphanReport(ctx, 10)
	if err != nil {
		t.Fatalf("StorageOrphanReport: %v", err)
	}
	if !report.Supported || report.OrphanCount != 1 || len(report.Orphans) != 1 || report.Orphans[0].ObjectKey != oldKey {
		t.Fatalf("report = %+v, want only the backdated orphan %s", report, oldKey)
	}

	purged, err := service.PurgeStorageOrphans(ctx, []string{oldKey, youngKey}, false, 10)
	if err != nil {
		t.Fatalf("PurgeStorageOrphans: %v", err)
	}
	if purged.Deleted != 1 || purged.Skipped != 1 {
		t.Fatalf("purge = %+v, want 1 deleted and 1 skipped", purged)
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("old orphan still present: %v", err)
	}
	youngPath := filepath.Join(blobs.root, youngKey[:2], youngKey[2:4], youngKey)
	if _, err := os.Stat(youngPath); err != nil {
		t.Fatalf("young orphan must survive the purge: %v", err)
	}
}
