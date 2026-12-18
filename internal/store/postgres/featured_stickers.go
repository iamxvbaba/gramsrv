package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"telesrv/internal/store"
	"telesrv/internal/store/postgres/sqlcgen"
)

// FeaturedStickerReadStore persists per-account featured sticker/emoji read state.
type FeaturedStickerReadStore struct {
	db sqlcgen.DBTX
}

func NewFeaturedStickerReadStore(db sqlcgen.DBTX) *FeaturedStickerReadStore {
	return &FeaturedStickerReadStore{db: db}
}

var _ store.FeaturedStickerReadStore = (*FeaturedStickerReadStore)(nil)

func (s *FeaturedStickerReadStore) ListFeaturedStickerReadIDs(ctx context.Context, userID int64, limit int) ([]int64, error) {
	if s == nil || s.db == nil || userID <= 0 {
		return nil, nil
	}
	if limit <= 0 || limit > store.MaxFeaturedStickerReadIDsPerUser {
		limit = store.MaxFeaturedStickerReadIDsPerUser
	}
	rows, err := s.db.Query(ctx, `
SELECT set_id
FROM featured_sticker_reads
WHERE user_id = $1
ORDER BY read_at DESC, set_id DESC
LIMIT $2`, userID, limit)
	if err != nil {
		return nil, fmt.Errorf("list featured sticker reads: %w", err)
	}
	defer rows.Close()
	out := make([]int64, 0)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan featured sticker read: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate featured sticker reads: %w", err)
	}
	return out, nil
}

func (s *FeaturedStickerReadStore) MarkFeaturedStickersRead(ctx context.Context, userID int64, setIDs []int64) error {
	if s == nil || s.db == nil || userID <= 0 || len(setIDs) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(setIDs))
	seen := make(map[int64]struct{}, len(setIDs))
	for _, id := range setIDs {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil
	}
	return withTx(ctx, s.db, "mark featured stickers read", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
INSERT INTO featured_sticker_reads (user_id, set_id, read_at)
SELECT $1, unnest($2::bigint[]), now()
ON CONFLICT (user_id, set_id) DO UPDATE SET read_at = now()`, userID, ids); err != nil {
			return fmt.Errorf("mark featured stickers read: %w", err)
		}
		if _, err := tx.Exec(ctx, `
DELETE FROM featured_sticker_reads
WHERE user_id = $1
  AND set_id IN (
      SELECT set_id FROM featured_sticker_reads
      WHERE user_id = $1
      ORDER BY read_at DESC, set_id DESC
      OFFSET $2
  )`, userID, store.MaxFeaturedStickerReadIDsPerUser); err != nil {
			return fmt.Errorf("trim featured sticker reads: %w", err)
		}
		return nil
	})
}
