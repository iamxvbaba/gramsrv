package store

import (
	"context"

	"telesrv/internal/domain"
)

// ChannelStatsRollupStore is the optional capability for materializing and
// reading daily channel statistics rollups. Production workers use it to
// backfill complete UTC days under a lease; stats reads overlay available
// complete-day rollups onto direct results.
type ChannelStatsRollupStore interface {
	RefreshChannelStatsRollups(ctx context.Context, req domain.ChannelStatsRollupRefreshRequest) (domain.ChannelStatsRollupRefreshResult, error)
	GetChannelStatsRollups(ctx context.Context, channelID int64, period domain.StatsPeriod) ([]domain.ChannelStatsRollupDay, error)
	ListChannelStatsRollupChannelIDs(ctx context.Context, afterID int64, limit int) ([]int64, error)
}
