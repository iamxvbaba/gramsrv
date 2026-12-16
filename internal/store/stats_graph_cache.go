package store

import "context"

// StatsGraphCacheStore persists short-lived rendered statistics graph JSON
// keyed by the signed zoom-token claim (including any zoomed period). The
// cache is shared across instances so stats.loadAsyncGraph can be served
// without recomputing the underlying statistics queries; ownership and channel
// access are still revalidated before a cache entry is used.
type StatsGraphCacheStore interface {
	GetStatsGraphCache(ctx context.Context, key string, now int) (string, bool, error)
	PutStatsGraphCache(ctx context.Context, key, data string, expires int) error
	DeleteExpiredStatsGraphCache(ctx context.Context, now int, limit int) (int, error)
}
