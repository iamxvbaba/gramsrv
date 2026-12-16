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

// StatsRollupMetrics receives bounded worker observability signals. Outcomes
// are fixed strings: written, lease_held, empty, or error.
type StatsRollupMetrics interface {
	StatsRollupRefresh(outcome string)
	StatsRollupCycle(listedChannels, writtenChannels, writtenDays int, err error)
}

// StatsRollupWorker periodically materializes recent complete UTC days for a
// bounded page of channels. Each day refresh is lease-protected by the store,
// so multiple instances can run the worker without duplicating a day snapshot.
type StatsRollupWorker struct {
	store    StatsRollupStore
	owner    string
	logger   *zap.Logger
	metrics  StatsRollupMetrics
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
		days = 14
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

func (w *StatsRollupWorker) WithStatsRollupMetrics(metrics StatsRollupMetrics) *StatsRollupWorker {
	if w != nil {
		w.metrics = metrics
	}
	return w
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
		if w.metrics != nil {
			w.metrics.StatsRollupCycle(0, 0, 0, err)
		}
		return
	}
	if len(channels) < w.batch {
		w.cursor = 0
	} else {
		w.cursor = channels[len(channels)-1]
	}
	writtenDays := 0
	writtenChannels := 0
	writtenChannelIDs := make(map[int64]struct{})
	for offset := 1; offset <= w.days; offset++ {
		dayStart := int(currentDay - int64(offset)*86400)
		period := domain.StatsPeriod{MinDate: dayStart, MaxDate: dayStart + 86400}
		for _, channelID := range channels {
			// Capture wall-clock time per refresh, not once per potentially long
			// cycle: lease expiry and period timestamps must not age by minutes.
			result, err := w.store.RefreshChannelStatsRollups(ctx, domain.ChannelStatsRollupRefreshRequest{
				ChannelID: channelID,
				Period:    period,
				Owner:     w.owner,
				LeaseTTL:  w.leaseTTL,
				Now:       int(time.Now().Unix()),
			})
			if err != nil {
				w.logger.Debug("failed to refresh channel stats rollup day",
					zap.Int64("channel_id", channelID),
					zap.Int("day", dayStart),
					zap.Error(err),
				)
				if w.metrics != nil {
					w.metrics.StatsRollupRefresh("error")
				}
				continue
			}
			switch {
			case !result.Acquired:
				if w.metrics != nil {
					w.metrics.StatsRollupRefresh("lease_held")
				}
			case result.DaysWritten > 0:
				writtenDays += result.DaysWritten
				if _, seen := writtenChannelIDs[channelID]; !seen {
					writtenChannelIDs[channelID] = struct{}{}
					writtenChannels++
				}
				if w.metrics != nil {
					w.metrics.StatsRollupRefresh("written")
				}
			default:
				if w.metrics != nil {
					w.metrics.StatsRollupRefresh("empty")
				}
			}
		}
	}
	if writtenDays > 0 {
		w.logger.Info("materialized channel stats rollups",
			zap.Int("channels", writtenChannels),
			zap.Int("days", writtenDays),
		)
	}
	if w.metrics != nil {
		w.metrics.StatsRollupCycle(len(channels), writtenChannels, writtenDays, nil)
	}
}
