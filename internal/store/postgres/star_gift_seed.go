package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// SeedCatalogIfEmpty serializes startup seeding with other catalog creators.
// Disabled gifts also count as existing catalog entries.
func (s *StarGiftStore) SeedCatalogIfEmpty(ctx context.Context, seed func(*StarGiftStore) error) error {
	return withTx(ctx, s.db, "seed starter star gifts", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('star_gift_catalog', 0))`); err != nil {
			return fmt.Errorf("lock star gift catalog: %w", err)
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM star_gift_catalog)`).Scan(&exists); err != nil {
			return fmt.Errorf("check star gift catalog: %w", err)
		}
		if exists {
			return nil
		}
		return seed(NewStarGiftStore(tx))
	})
}
