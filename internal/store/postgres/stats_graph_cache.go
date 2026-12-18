package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"telesrv/internal/store"
	"telesrv/internal/store/postgres/sqlcgen"
)

// StatsGraphCacheStore implements store.StatsGraphCacheStore on PostgreSQL.
type StatsGraphCacheStore struct {
	db sqlcgen.DBTX
}

var _ store.StatsGraphCacheStore = (*StatsGraphCacheStore)(nil)

func NewStatsGraphCacheStore(db sqlcgen.DBTX) *StatsGraphCacheStore {
	return &StatsGraphCacheStore{db: db}
}

func (s *StatsGraphCacheStore) GetStatsGraphCache(ctx context.Context, key string, now int) (string, bool, error) {
	if s == nil || s.db == nil || key == "" {
		return "", false, nil
	}
	var data string
	err := s.db.QueryRow(ctx, `
SELECT graph_json
FROM stats_graph_cache
WHERE cache_key = $1 AND expires_at > $2`, key, int64(now)).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("get stats graph cache: %w", err)
	}
	return data, true, nil
}

func (s *StatsGraphCacheStore) PutStatsGraphCache(ctx context.Context, key, data string, expires int) error {
	if s == nil || s.db == nil || key == "" || data == "" {
		return fmt.Errorf("invalid stats graph cache entry")
	}
	if _, err := s.db.Exec(ctx, `
INSERT INTO stats_graph_cache (cache_key, graph_json, expires_at)
VALUES ($1, $2, $3)
ON CONFLICT (cache_key)
DO UPDATE SET graph_json = EXCLUDED.graph_json, expires_at = EXCLUDED.expires_at, created_at = now()`,
		key, data, int64(expires)); err != nil {
		return fmt.Errorf("put stats graph cache: %w", err)
	}
	return nil
}

func (s *StatsGraphCacheStore) DeleteExpiredStatsGraphCache(ctx context.Context, now int, limit int) (int, error) {
	if s == nil || s.db == nil || limit <= 0 {
		return 0, nil
	}
	tag, err := s.db.Exec(ctx, `
WITH expired AS (
    SELECT cache_key
    FROM stats_graph_cache
    WHERE expires_at <= $1
    ORDER BY expires_at
    LIMIT $2
)
DELETE FROM stats_graph_cache c
USING expired e
WHERE c.cache_key = e.cache_key`, int64(now), limit)
	if err != nil {
		return 0, fmt.Errorf("delete expired stats graph cache: %w", err)
	}
	return int(tag.RowsAffected()), nil
}
