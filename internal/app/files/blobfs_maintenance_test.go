package files

import (
	"context"
	"os"
	"path/filepath"
	"testing"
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
