package maintenance

import (
	"context"
	"time"

	"go.uber.org/zap"

	"telesrv/internal/domain"
)

// StatsRollupStore is the bounded channel enumeration + day rollup capability
// used by StatsRollupWorker.
type StatsRollupStore interface {
	ListChannelStatsRollupChannelIDs(ctx context.Context, afterID int64, limit int) ([]int64, error)
	RefreshChannelStatsRollups(ctx context.Context, req domain.ChannelStatsRollupRefreshRequest) (domain.ChannelStatsRollupRefreshResult, error)
}

// StatsRollupWorker periodically materializes recent complete UTC days for a
// bounded page of channels. Each day refresh is lease-protected by the store,
// so multiple instances can run the worker without duplicating a day snapshot.
type StatsRollupWorker struct {
	store    StatsRollupStore
	owner    string
	logger   *zap.Logger
	interval time.Duration
	days     int
	batch    int
	leaseTTL int
	cursor   int64
}

func NewStatsRollupWorker(store StatsRollupStore, owner string, logger *zap.Logger, interval time.Duration, days, batch, leaseTTL int) *StatsRollupWorker {
	if logger == nil {
		logger = zap.NewNop()
	}
	if owner == "" {
		owner = "stats-rollup"
	}
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	if days <= 0 {
		days = 2
	}
	if batch <= 0 {
		batch = 100
	}
	if leaseTTL <= 0 {
		leaseTTL = 300
	}
	return &StatsRollupWorker{
		store:    store,
		owner:    owner,
		logger:   logger,
		interval: interval,
		days:     days,
		batch:    batch,
		leaseTTL: leaseTTL,
	}
}

func (w *StatsRollupWorker) Run(ctx context.Context) {
	if w == nil || w.store == nil {
		return
	}
	w.runOnce(ctx)
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.runOnce(ctx)
		}
	}
}

func (w *StatsRollupWorker) runOnce(ctx context.Context) {
	if w == nil || w.store == nil {
		return
	}
	now := time.Now().Unix()
	currentDay := now - now%86400
	channels, err := w.store.ListChannelStatsRollupChannelIDs(ctx, w.cursor, w.batch)
	if err != nil {
		w.logger.Warn("failed to list channels for stats rollup", zap.Error(err))
		return
	}
	if len(channels) < w.batch {
		w.cursor = 0
	} else {
		w.cursor = channels[len(channels)-1]
	}
	writtenDays := 0
	writtenChannels := 0
	for offset := 1; offset <= w.days; offset++ {
		dayStart := int(currentDay - int64(offset)*86400)
		period := domain.StatsPeriod{MinDate: dayStart, MaxDate: dayStart + 86400}
		for _, channelID := range channels {
			result, err := w.store.RefreshChannelStatsRollups(ctx, domain.ChannelStatsRollupRefreshRequest{
				ChannelID: channelID,
				Period:    period,
				Owner:     w.owner,
				LeaseTTL:  w.leaseTTL,
				Now:       int(now),
			})
			if err != nil {
				w.logger.Debug("failed to refresh channel stats rollup day",
					zap.Int64("channel_id", channelID),
					zap.Int("day", dayStart),
					zap.Error(err),
				)
				continue
			}
			if result.Acquired && result.DaysWritten > 0 {
				writtenChannels++
				writtenDays += result.DaysWritten
			}
		}
	}
	if writtenDays > 0 {
		w.logger.Info("materialized channel stats rollups",
			zap.Int("channels", writtenChannels),
			zap.Int("days", writtenDays),
		)
	}
}
