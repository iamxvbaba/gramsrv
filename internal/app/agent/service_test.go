package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

func TestDisconnectRemovesStaleProviderKeyAfterCatalogRollover(t *testing.T) {
	ctx := context.Background()
	store := memory.NewAgentSettingsStore()
	clock := func() time.Time { return time.Unix(1_700_000_000, 0) }
	oldService := New(Config{
		Store: store,
		Providers: []domain.AgentProvider{{
			ID:     "legacy",
			Title:  "Legacy Provider",
			Models: []domain.AgentModel{{ID: "legacy-model", Name: "Legacy Model"}},
		}},
		Clock: clock,
	})
	if _, err := oldService.Connect(ctx, 7, "legacy", "secret-key-1234"); err != nil {
		t.Fatalf("connect legacy provider: %v", err)
	}
	// Operator removes/renames the provider from the catalog while the
	// account still holds the old connected-key metadata.
	rolled := New(Config{
		Store: store,
		Providers: []domain.AgentProvider{{
			ID:     "renamed",
			Title:  "Renamed Provider",
			Models: []domain.AgentModel{{ID: "new-model", Name: "New Model"}},
		}},
		Clock: clock,
	})
	settings, err := rolled.Disconnect(ctx, 7, "legacy")
	if err != nil {
		t.Fatalf("disconnect stale provider: %v", err)
	}
	if len(settings.Keys) != 0 || settings.ActiveProvider != "" {
		t.Fatalf("settings after stale disconnect = %+v, want no keys and no active provider", settings)
	}
	stored, found, err := store.GetAgentSettings(ctx, 7)
	if err != nil || !found || len(stored.Keys) != 0 || stored.ActiveProvider != "" {
		t.Fatalf("stored settings = %+v found=%v err=%v", stored, found, err)
	}
	// Now that nothing references the legacy provider it is truly unknown.
	if _, err := rolled.Disconnect(ctx, 7, "legacy"); !errors.Is(err, domain.ErrAgentProviderInvalid) {
		t.Fatalf("second disconnect err = %v, want ErrAgentProviderInvalid", err)
	}
	if _, err := rolled.Disconnect(ctx, 7, ""); !errors.Is(err, domain.ErrAgentProviderInvalid) {
		t.Fatalf("empty provider err = %v, want ErrAgentProviderInvalid", err)
	}
}
