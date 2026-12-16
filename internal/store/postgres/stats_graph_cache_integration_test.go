package postgres

import (
	"context"
	"testing"
)

func TestStatsGraphCachePostgresRoundTripAndCleanup(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	store := NewStatsGraphCacheStore(pool)
	cleanup := func() {
		_, _ = pool.Exec(ctx, `DELETE FROM stats_graph_cache WHERE cache_key LIKE 'test_stats_graph_%'`)
	}
	cleanup()
	t.Cleanup(cleanup)
	now := 1_700_611_200
	if err := store.PutStatsGraphCache(ctx, "test_stats_graph_live", `{"columns":[["x"]]}`, now+300); err != nil {
		t.Fatalf("put live: %v", err)
	}
	if err := store.PutStatsGraphCache(ctx, "test_stats_graph_old", `{"columns":[]}`, now+10); err != nil {
		t.Fatalf("put old: %v", err)
	}
	if data, ok, err := store.GetStatsGraphCache(ctx, "test_stats_graph_live", now); err != nil || !ok || data != `{"columns":[["x"]]}` {
		t.Fatalf("get live = %q/%v/%v", data, ok, err)
	}
	if _, ok, err := store.GetStatsGraphCache(ctx, "test_stats_graph_old", now+100); err != nil || ok {
		t.Fatalf("expired get = ok:%v err:%v, want miss", ok, err)
	}
	if deleted, err := store.DeleteExpiredStatsGraphCache(ctx, now+100, 100); err != nil || deleted < 1 {
		t.Fatalf("cleanup = %d/%v, want at least 1 deleted", deleted, err)
	}
}
