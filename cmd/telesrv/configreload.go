package main

import (
	"context"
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

	apply := func() {
		rows, err := store.ListServerConfig(ctx)
		if err != nil {
			logger.Warn("config reload: read overrides", zap.Error(err))
			return
		}
		overrides := make(map[string]string, len(rows))
		for _, row := range rows {
			overrides[row.Key] = row.Value
		}
		version, err := store.CurrentVersion(ctx)
		if err != nil {
			logger.Warn("config reload: read version", zap.Error(err))
			return
		}
		origin := "default"
		if len(overrides) > 0 {
			origin = "postgres"
		}
		snap, err := config.BuildSnapshot(base, overrides, uint64(version), config.BuildOptions{Mode: configMode(), Origin: origin})
		if err != nil {
			logger.Error("config reload: build snapshot", zap.Error(err))
			return
		}
		result, err := mgr.Apply(ctx, snap)
		if err != nil {
			logger.Error("config reload: apply", zap.Error(err))
			return
		}
		if !result.Applied {
			return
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
	}

	apply()
	// Record that this process started at the current revision: any Restart
	// change up to now has been applied, so its feature stops showing "restart
	// pending" (spec 512). Best-effort; a failure only delays the badge clear.
	if version, err := store.CurrentVersion(ctx); err == nil && version > 0 {
		if err := store.RecordRestartAck(ctx, version, "telesrv", "startup"); err != nil {
			logger.Warn("config reload: record restart ack", zap.Error(err))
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
				apply()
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
// Restart-class change saved in the UI is applied at startup. It is best-effort:
// an unavailable database or a missing table yields no overrides.
func loadPersistedOverrides(ctx context.Context, dsn string) map[string]string {
	if strings.TrimSpace(dsn) == "" {
		return nil
	}
	pool, err := postgres.Open(ctx, dsn)
	if err != nil {
		return nil
	}
	defer pool.Close()
	rows, err := postgres.NewServerConfigStore(pool, config.FeatureFor).ListServerConfig(ctx)
	if err != nil {
		return nil
	}
	out := make(map[string]string, len(rows))
	for _, row := range rows {
		out[row.Key] = row.Value
	}
	return out
}
