package memory

import (
	"context"
	"testing"
)

func TestStatsGraphCacheStoreExpiryAndCleanup(t *testing.T) {
	ctx := context.Background()
	cache := NewStatsGraphCacheStore()
	if err := cache.PutStatsGraphCache(ctx, "live", `{"columns":[]}`, 200); err != nil {
		t.Fatalf("put live: %v", err)
	}
	if err := cache.PutStatsGraphCache(ctx, "old", `{"columns":[]}`, 100); err != nil {
		t.Fatalf("put old: %v", err)
	}
	if data, ok, err := cache.GetStatsGraphCache(ctx, "live", 150); err != nil || !ok || data == "" {
		t.Fatalf("get live = %q/%v/%v, want hit", data, ok, err)
	}
	if data, ok, err := cache.GetStatsGraphCache(ctx, "old", 150); err != nil || ok || data != "" {
		t.Fatalf("get old = %q/%v/%v, want miss", data, ok, err)
	}
	if deleted, err := cache.DeleteExpiredStatsGraphCache(ctx, 150, 10); err != nil || deleted != 0 {
		t.Fatalf("cleanup at 150 = %d/%v, want 0 because old was already evicted on read", deleted, err)
	}
	if deleted, err := cache.DeleteExpiredStatsGraphCache(ctx, 200, 10); err != nil || deleted != 1 {
		t.Fatalf("cleanup at 200 = %d/%v, want 1", deleted, err)
	}
	if _, ok, _ := cache.GetStatsGraphCache(ctx, "live", 199); ok {
		t.Fatalf("expired entry still readable before cleanup boundary")
	}
}
