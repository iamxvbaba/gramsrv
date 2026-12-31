package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
)

func TestRetryDependencySucceedsAfterFailures(t *testing.T) {
	attempts := 0
	value, err := retryDependency(context.Background(), zap.NewNop(), "postgres", time.Second, time.Millisecond, func(context.Context) (string, error) {
		attempts++
		if attempts < 3 {
			return "", errors.New("connection refused")
		}
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("retryDependency: %v", err)
	}
	if value != "ok" || attempts != 3 {
		t.Fatalf("value=%q attempts=%d, want ok/3", value, attempts)
	}
}

func TestRetryDependencyTimeout(t *testing.T) {
	_, err := retryDependency(context.Background(), zap.NewNop(), "redis", 15*time.Millisecond, time.Millisecond, func(context.Context) (int, error) {
		return 0, errors.New("connection refused")
	})
	if err == nil || !strings.Contains(err.Error(), "redis not ready") {
		t.Fatalf("err = %v, want redis timeout error", err)
	}
}

func TestRetryDependencyBoundsHungAttempt(t *testing.T) {
	started := time.Now()
	_, err := retryDependency(context.Background(), zap.NewNop(), "postgres", 30*time.Millisecond, time.Millisecond, func(ctx context.Context) (int, error) {
		<-ctx.Done()
		return 0, ctx.Err()
	})
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("hung attempt was not bounded by timeout: elapsed %s", elapsed)
	}
}

func TestRetryDependencyContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := retryDependency(ctx, zap.NewNop(), "postgres", time.Minute, time.Millisecond, func(context.Context) (int, error) {
		return 0, errors.New("connection refused")
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}
