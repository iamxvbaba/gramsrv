package main

import (
	"context"
	"fmt"
	"time"

	"go.uber.org/zap"
)

// retryDependency runs fn until it succeeds, ctx is cancelled, or timeout
// elapses. Each attempt receives a context bounded by the remaining retry
// budget, so a hung connect cannot outlive the startup timeout. It exists so a
// host reboot where systemd starts gramsrv alongside docker does not fail the
// first start merely because Postgres/Redis containers need a few more seconds
// to accept connections. Repeated failures log the same warning message, which
// the logger's dedup core collapses.
func retryDependencyErr(ctx context.Context, logger *zap.Logger, name string, timeout, interval time.Duration, fn func(context.Context) error) error {
	_, err := retryDependency(ctx, logger, name, timeout, interval, func(attemptCtx context.Context) (struct{}, error) {
		return struct{}{}, fn(attemptCtx)
	})
	return err
}

func retryDependency[T any](ctx context.Context, logger *zap.Logger, name string, timeout, interval time.Duration, fn func(context.Context) (T, error)) (T, error) {
	var zero T
	if timeout <= 0 {
		return fn(ctx)
	}
	if interval <= 0 {
		interval = time.Second
	}
	attemptCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	attempt := 0
	var lastErr error
	for {
		value, err := fn(attemptCtx)
		if err == nil {
			return value, nil
		}
		lastErr = err
		attempt++
		if attemptCtx.Err() == nil && logger != nil {
			logger.Warn("dependency not ready; retrying",
				zap.String("dependency", name),
				zap.Int("attempt", attempt),
				zap.Duration("retry_in", interval),
				zap.Error(err))
		}
		timer := time.NewTimer(interval)
		select {
		case <-attemptCtx.Done():
			timer.Stop()
			if ctx.Err() != nil {
				return zero, ctx.Err()
			}
			return zero, fmt.Errorf("%s not ready within %s: %w", name, timeout, lastErr)
		case <-timer.C:
		}
	}
}
