package main

import (
	"context"
	"testing"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"telesrv/internal/config"
)

// TestLogLevelSubscriberAppliesLevel proves the Phase E hot path: a snapshot
// carrying a different TELESRV_LOG_LEVEL changes the live logger's level with
// no restart.
func TestLogLevelSubscriberAppliesLevel(t *testing.T) {
	level := zap.NewAtomicLevelAt(zapcore.InfoLevel)
	sub := logLevelSubscriber{level: level}

	if sub.ReloadClass() != config.ReloadHot {
		t.Fatalf("reload class = %v, want hot", sub.ReloadClass())
	}
	if err := sub.Reload(context.Background(), config.Config{LogLevel: "debug"}); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if level.Level() != zapcore.DebugLevel {
		t.Fatalf("level = %v, want debug", level.Level())
	}
	// An unknown level is rejected rather than silently ignored.
	if err := sub.Reload(context.Background(), config.Config{LogLevel: "nope"}); err == nil {
		t.Fatal("expected an error for an invalid level")
	}
}
