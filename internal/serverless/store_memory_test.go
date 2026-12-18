package serverless

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestMemoryStorePutBlobRequiresPreparedBundle(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	now := time.Unix(1_700_000_000, 0)
	store.now = func() time.Time { return now }
	if _, err := store.RegisterToken("app1:secret", 1); err != nil {
		t.Fatalf("register: %v", err)
	}
	content := []byte("hello")
	sum := sha256.Sum256(content)
	hash := hex.EncodeToString(sum[:])
	manifest := map[string]StaticFile{"index.html": {Hash: hash, Size: int64(len(content))}}
	prepared, err := store.PrepareStatic(ctx, "app1", manifest, json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("PrepareStatic: %v", err)
	}

	if err := store.PutBlob(ctx, "app1", hash, "", content); !errors.Is(err, ErrStaticBundleUnavailable) {
		t.Fatalf("empty bundle PutBlob err = %v, want unavailable", err)
	}
	if err := store.PutBlob(ctx, "app1", hash, "unprepared", content); !errors.Is(err, ErrStaticBundleUnavailable) {
		t.Fatalf("unprepared bundle PutBlob err = %v, want unavailable", err)
	}
	if err := store.PutBlob(ctx, "app1", hash, prepared.Hash, content); err != nil {
		t.Fatalf("prepared PutBlob: %v", err)
	}

	now = now.Add(prepareTTL + time.Second)
	if err := store.PutBlob(ctx, "app1", hash, prepared.Hash, content); !errors.Is(err, ErrStaticBundleUnavailable) {
		t.Fatalf("expired bundle PutBlob err = %v, want unavailable", err)
	}
}

func TestMemoryStorePreparesBoundedBundles(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	if _, err := store.RegisterToken("app1:secret", 1); err != nil {
		t.Fatalf("register: %v", err)
	}
	for i := 0; i < memoryStaticMaxBundles; i++ {
		config, _ := json.Marshal(map[string]int{"v": i})
		if _, err := store.PrepareStatic(ctx, "app1", nil, config); err != nil {
			t.Fatalf("PrepareStatic %d: %v", i, err)
		}
	}
	config, _ := json.Marshal(map[string]int{"v": memoryStaticMaxBundles})
	if _, err := store.PrepareStatic(ctx, "app1", nil, config); err == nil {
		t.Fatal("PrepareStatic exceeded the bundle cap")
	}
}
