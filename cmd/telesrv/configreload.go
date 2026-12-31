package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"telesrv/internal/config"
	"telesrv/internal/store/postgres"
)

// configreload.go is the telesrv side of the Configuration Center hot reload
// (docs/configuration-center.md Phase E). It owns the snapshot manager,
// registers the Hot subscribers, and polls the config store for new revisions.
//
// The trait under test: a Hot change (TELESRV_LOG_LEVEL today) takes effect on
// the running process without a restart. Rebuild/Restart settings are persisted
// and reported but not silently applied (CFG-008).

// configReloadInterval is how often the process checks for a new revision. It
// bounds cross-instance convergence latency.
const configReloadInterval = 15 * time.Second

// logLevelSubscriber applies TELESRV_LOG_LEVEL to the live logger. It is a Hot
// subscriber: the swap is atomic and idempotent.
type logLevelSubscriber struct {
	level zap.AtomicLevel
}

func (logLevelSubscriber) ReloadClass() config.ReloadClass { return config.ReloadHot }

func (s logLevelSubscriber) Reload(_ context.Context, next config.Config) error {
	var parsed zapcore.Level
	if err := parsed.UnmarshalText([]byte(strings.ToLower(strings.TrimSpace(next.LogLevel)))); err != nil {
		return err
	}
	s.level.SetLevel(parsed)
	return nil
}

// startConfigReloader builds the manager, registers subscribers, applies the
// current snapshot once, then polls for new revisions until ctx is cancelled.
func startConfigReloader(ctx context.Context, logger *zap.Logger, base config.Config, level zap.AtomicLevel, store *postgres.ServerConfigStore) {
	mgr := config.NewManager()
	mgr.Subscribe(logLevelSubscriber{level: level})

	applyOnce := func() bool {
		rows, err := store.ListServerConfig(ctx)
		if err != nil {
			logger.Warn("config reload: read overrides", zap.Error(err))
			return false
		}
		overrides := make(map[string]string, len(rows))
		for _, row := range rows {
			overrides[row.Key] = row.Value
		}
		version, err := store.CurrentVersion(ctx)
		if err != nil {
			logger.Warn("config reload: read version", zap.Error(err))
			return false
		}
		origin := "default"
		if len(overrides) > 0 {
			origin = "postgres"
		}
		snap, err := config.BuildSnapshot(base, overrides, uint64(version), config.BuildOptions{Mode: configMode(), Origin: origin})
		if err != nil {
			logger.Error("config reload: build snapshot", zap.Error(err))
			return false
		}
		result, err := mgr.Apply(ctx, snap)
		if err != nil {
			logger.Error("config reload: apply", zap.Error(err))
			return false
		}
		if !result.Applied {
			// An identical snapshot is still "the current revision is applied",
			// so the boot record below is still valid; but do not log an apply.
			return true
		}
		// Observable apply line (section 11). No secret value is ever logged.
		logger.Info("config applied",
			zap.Uint64("version", result.Version),
			zap.Int("hot", result.Hot),
			zap.Int("rebuild", result.Rebuild),
			zap.Int("restart", result.Restart),
			zap.String("origin", origin),
		)
		if result.Degraded {
			logger.Warn("config applied in degraded state", zap.Strings("errors", result.Errors))
		}
		return true
	}

	// Record the restart only when the boot snapshot built and applied cleanly:
	// a validation failure must not clear the "restart pending" badge for a
	// configuration the process did not actually adopt. Note this is a shared
	// record: the first instance to start clears the badge for all, which is
	// fine while every instance reads the same revision; per-instance acks are a
	// follow-up for heterogeneous fleets.
	if applyOnce() {
		if version, err := store.CurrentVersion(ctx); err == nil && version > 0 {
			if err := store.RecordRestartAck(ctx, version, "telesrv", "startup"); err != nil {
				logger.Warn("config reload: record restart ack", zap.Error(err))
			}
		}
	}
	go func() {
		ticker := time.NewTicker(configReloadInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				applyOnce()
			}
		}
	}()
}

// configMode reports TELESRV_CONFIG_MODE, defaulting to development.
func configMode() string {
	if v := strings.TrimSpace(os.Getenv("TELESRV_CONFIG_MODE")); v != "" {
		return v
	}
	return "development"
}

// loadPersistedOverrides reads the non-secret overrides from server_config so a
// Restart-class change saved in the UI is applied at startup. ctx bounds the
// connect/query attempt; the caller retries startup-time failures until
// Postgres is reachable. A missing table is treated as "no overrides" so fresh
// databases can still start.
func loadPersistedOverrides(ctx context.Context, dsn string) (map[string]string, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, nil
	}
	pool, err := postgres.Open(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("connect postgres: %w", err)
	}
	defer pool.Close()
	rows, err := postgres.NewServerConfigStore(pool, config.FeatureFor).ListServerConfig(ctx)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "does not exist") {
			return nil, nil
		}
		return nil, fmt.Errorf("list server_config: %w", err)
	}
	out := make(map[string]string, len(rows))
	for _, row := range rows {
		out[row.Key] = row.Value
	}
	return out, nil
}
