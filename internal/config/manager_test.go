package config

import (
	"context"
	"errors"
	"testing"
)

func TestBuildSnapshotValidatesAndOverlays(t *testing.T) {
	base := Config{}
	snap, err := BuildSnapshot(base, map[string]string{
		"TELESRV_LOG_LEVEL":    "debug",
		"TELESRV_PUSH_ENABLED": "true",
	}, 7, BuildOptions{Mode: "production", Origin: "postgres"})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if snap.Version != 7 {
		t.Fatalf("version = %d", snap.Version)
	}
	if snap.Config.LogLevel != "debug" || !snap.Config.PushEnabled {
		t.Fatalf("hot overlay not applied: %+v", snap.Config)
	}
	if snap.Source.Mode != "production" || snap.Source.Origin != "postgres" {
		t.Fatalf("source = %+v", snap.Source)
	}
}

func TestBuildSnapshotRejectsReservedKeys(t *testing.T) {
	cases := map[string]string{
		"unknown":   "TELESRV_NOPE",
		"bootstrap": "TELESRV_CONFIG_MODE",
		"secret":    "TELESRV_SMTP_PASSWORD",
	}
	for name, key := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := BuildSnapshot(Config{}, map[string]string{key: "x"}, 1, BuildOptions{}); err == nil {
				t.Fatalf("expected %s to be rejected", key)
			}
		})
	}
}

type recordingSubscriber struct {
	class ReloadClass
	name  string
	order *[]string
	err   error
}

func (s recordingSubscriber) ReloadClass() ReloadClass { return s.class }
func (s recordingSubscriber) Reload(context.Context, Config) error {
	*s.order = append(*s.order, s.name)
	return s.err
}

func TestManagerAppliesInReloadOrder(t *testing.T) {
	m := NewManager()
	var order []string
	// Registered out of order on purpose.
	m.Subscribe(recordingSubscriber{class: ReloadRestart, name: "restart", order: &order})
	m.Subscribe(recordingSubscriber{class: ReloadHot, name: "hot", order: &order})
	m.Subscribe(recordingSubscriber{class: ReloadRebuild, name: "rebuild", order: &order})

	result, err := m.Apply(context.Background(), Snapshot{Version: 1, Values: map[string]any{}})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	want := []string{"hot", "rebuild", "restart"}
	if len(order) != len(want) {
		t.Fatalf("order = %v", order)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order = %v, want %v", order, want)
		}
	}
	if !result.Applied || result.Hot != 1 || result.Rebuild != 1 || result.Restart != 1 {
		t.Fatalf("result = %+v", result)
	}
}

func TestManagerIdempotentAndValidationKeepsPrevious(t *testing.T) {
	m := NewManager()
	snap := Snapshot{Version: 1, Values: map[string]any{"TELESRV_LOG_LEVEL": "info"}}
	if _, err := m.Apply(context.Background(), snap); err != nil {
		t.Fatalf("first apply: %v", err)
	}
	// Identical snapshot: no-op (CFG-011).
	result, err := m.Apply(context.Background(), Snapshot{Version: 2, Values: map[string]any{"TELESRV_LOG_LEVEL": "info"}})
	if err != nil || result.Applied {
		t.Fatalf("idempotent apply applied=%v err=%v", result.Applied, err)
	}
	// A candidate that fails validation must not replace the active snapshot
	// (CFG-010).
	if _, err := m.Apply(context.Background(), Snapshot{Version: 3, Values: map[string]any{"TELESRV_NOPE": 1}}); err == nil {
		t.Fatal("expected validation failure")
	}
	if got := m.Current(); got == nil || got.Version != 1 {
		t.Fatalf("previous snapshot not kept: %+v", got)
	}
}

func TestManagerRebuildErrorDegrades(t *testing.T) {
	m := NewManager()
	m.Subscribe(recordingSubscriber{class: ReloadRebuild, name: "rebuild", order: new([]string), err: errors.New("boom")})
	result, err := m.Apply(context.Background(), Snapshot{Version: 1, Values: map[string]any{}})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !result.Degraded || len(result.Errors) != 1 {
		t.Fatalf("result = %+v", result)
	}
}
