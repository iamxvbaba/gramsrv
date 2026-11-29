package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"
	"time"
)

func TestReadStoreStorageStatsDeduplicatesPhysicalObjects(t *testing.T) {
	store, pool := verificationReadStore(t)
	ctx := context.Background()
	before, err := store.StorageStats(ctx)
	if err != nil {
		t.Fatalf("StorageStats before: %v", err)
	}
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	sum := sha256.Sum256([]byte("admin-storage:" + suffix))
	objectKey := hex.EncodeToString(sum[:])
	locations := []string{"admin-storage:a:" + suffix, "admin-storage:b:" + suffix}
	for _, location := range locations {
		if _, err := pool.Exec(ctx, `
INSERT INTO file_blobs (location_key, backend, object_key, size, sha256, mime_type)
VALUES ($1, 'localfs', $2, 123, $3, 'application/octet-stream')`, location, objectKey, sum[:]); err != nil {
			t.Fatalf("insert file blob %s: %v", location, err)
		}
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM file_blobs WHERE location_key = ANY($1::text[])`, locations)
	})

	after, err := store.StorageStats(ctx)
	if err != nil {
		t.Fatalf("StorageStats after: %v", err)
	}
	if delta := after.PhysicalBytes - before.PhysicalBytes; delta != 123 {
		t.Fatalf("physical byte delta=%d, want shared object counted once", delta)
	}
	if delta := after.LogicalBytes - before.LogicalBytes; delta != 246 {
		t.Fatalf("logical byte delta=%d, want both location references", delta)
	}
	if after.ObjectCount-before.ObjectCount != 1 || after.ReferenceCount-before.ReferenceCount != 2 {
		t.Fatalf("object/reference deltas=%d/%d, want 1/2", after.ObjectCount-before.ObjectCount, after.ReferenceCount-before.ReferenceCount)
	}
}

func TestReadStoreListStorageObjectsPagesAndFilters(t *testing.T) {
	store, pool := verificationReadStore(t)
	ctx := context.Background()
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())

	makeKey := func(tag string) (string, []byte) {
		sum := sha256.Sum256([]byte("admin-list:" + tag + ":" + suffix))
		return hex.EncodeToString(sum[:]), sum[:]
	}
	bigKey, bigSum := makeKey("big")
	smallKey, smallSum := makeKey("small")
	// A private MIME prefix keeps the assertions unique even when the test
	// database already holds other storage objects.
	bigMime := "application/x-admin-list-big-" + suffix
	smallMime := "application/x-admin-list-small-" + suffix
	mimePrefix := "application/x-admin-list-"
	// A photo: location that the preview path accepts, so the row exercises the
	// representative-preview-location selection.
	bigLocation := "photo:9001:0"
	smallLocation := "admin-list:small:" + suffix
	insert := func(location, objectKey string, sum []byte, size int64, mime string) {
		if _, err := pool.Exec(ctx, `
INSERT INTO file_blobs (location_key, backend, object_key, size, sha256, mime_type)
VALUES ($1, 'localfs', $2, $3, $4, $5)`, location, objectKey, size, sum, mime); err != nil {
			t.Fatalf("insert file blob %s: %v", location, err)
		}
	}
	insert(bigLocation, bigKey, bigSum, 5000, bigMime)
	insert(smallLocation, smallKey, smallSum, 10, smallMime)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(),
			`DELETE FROM file_blobs WHERE location_key = ANY($1::text[])`,
			[]string{bigLocation, smallLocation})
	})

	// Largest-first is the default sort, so the big object leads its page.
	rows, hasMore, err := store.ListStorageObjects(ctx, "localfs", mimePrefix, "", "", "", 0, 1)
	if err != nil {
		t.Fatalf("ListStorageObjects: %v", err)
	}
	if len(rows) != 1 || rows[0].ObjectKey != bigKey {
		t.Fatalf("filtered rows=%+v, want the big object", rows)
	}
	if rows[0].SizeBytes != 5000 || rows[0].ReferenceCount != 1 || rows[0].MimeType != bigMime {
		t.Fatalf("row fields=%+v", rows[0])
	}
	if rows[0].PreviewLocationKey != bigLocation {
		t.Fatalf("preview location=%q, want %q", rows[0].PreviewLocationKey, bigLocation)
	}
	if !hasMore {
		t.Fatalf("hasMore=false with a second matching object behind the page")
	}

	// Ascending size puts the small object first and the offset pages past it.
	rows, hasMore, err = store.ListStorageObjects(ctx, "localfs", mimePrefix, "", "size", "asc", 0, 1)
	if err != nil {
		t.Fatalf("ListStorageObjects asc: %v", err)
	}
	if len(rows) != 1 || rows[0].ObjectKey != smallKey {
		t.Fatalf("asc first row=%+v, want small object", rows)
	}
	if !hasMore {
		t.Fatalf("hasMore=false on a limited page")
	}
	rows, _, err = store.ListStorageObjects(ctx, "localfs", mimePrefix, "", "size", "asc", 1, 1)
	if err != nil {
		t.Fatalf("ListStorageObjects page 2: %v", err)
	}
	if len(rows) != 1 || rows[0].ObjectKey != bigKey {
		t.Fatalf("page 2 row=%+v, want big object", rows)
	}
}
