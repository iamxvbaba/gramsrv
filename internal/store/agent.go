package store

import (
	"context"

	"telesrv/internal/domain"
)

// AgentSettingsStore persists the Layer 239 per-account agent configuration.
// Only connected-key metadata (provider, last four characters, connection date)
// is stored; the provider API key itself is never persisted.
type AgentSettingsStore interface {
	GetAgentSettings(ctx context.Context, userID int64) (domain.AgentSettings, bool, error)
	SaveAgentSettings(ctx context.Context, settings domain.AgentSettings) error
}
