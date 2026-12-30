package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"telesrv/internal/domain"
	"telesrv/internal/store"
	"telesrv/internal/store/postgres/sqlcgen"
)

// AgentSettingsStore implements store.AgentSettingsStore on PostgreSQL.
type AgentSettingsStore struct {
	db sqlcgen.DBTX
}

var _ store.AgentSettingsStore = (*AgentSettingsStore)(nil)

func NewAgentSettingsStore(db sqlcgen.DBTX) *AgentSettingsStore {
	return &AgentSettingsStore{db: db}
}

func (s *AgentSettingsStore) GetAgentSettings(ctx context.Context, userID int64) (domain.AgentSettings, bool, error) {
	if s == nil || s.db == nil || userID <= 0 {
		return domain.AgentSettings{}, false, domain.ErrAgentSettingsInvalid
	}
	var settings domain.AgentSettings
	var keys []byte
	err := s.db.QueryRow(ctx, `
SELECT user_id, keys, active_provider, model, model_name, effort
FROM agent_settings
WHERE user_id = $1`, userID).Scan(
		&settings.UserID, &keys, &settings.ActiveProvider,
		&settings.Model, &settings.ModelName, &settings.Effort,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.AgentSettings{}, false, nil
	}
	if err != nil {
		return domain.AgentSettings{}, false, fmt.Errorf("get agent settings: %w", err)
	}
	if len(keys) > 0 {
		if err := json.Unmarshal(keys, &settings.Keys); err != nil {
			return domain.AgentSettings{}, false, fmt.Errorf("decode agent provider keys: %w", err)
		}
	}
	if settings.Keys == nil {
		settings.Keys = []domain.AgentProviderKey{}
	}
	return settings, true, nil
}

func (s *AgentSettingsStore) SaveAgentSettings(ctx context.Context, settings domain.AgentSettings) error {
	if err := settings.Validate(); err != nil {
		return err
	}
	if s == nil || s.db == nil {
		return domain.ErrAgentSettingsInvalid
	}
	keys := settings.Keys
	if keys == nil {
		keys = []domain.AgentProviderKey{}
	}
	payload, err := json.Marshal(keys)
	if err != nil {
		return fmt.Errorf("encode agent provider keys: %w", err)
	}
	if _, err := s.db.Exec(ctx, `
INSERT INTO agent_settings (user_id, keys, active_provider, model, model_name, effort, updated_at)
VALUES ($1, $2::jsonb, $3, $4, $5, $6, now())
ON CONFLICT (user_id) DO UPDATE SET
keys = EXCLUDED.keys,
active_provider = EXCLUDED.active_provider,
model = EXCLUDED.model,
model_name = EXCLUDED.model_name,
effort = EXCLUDED.effort,
updated_at = now()`,
		settings.UserID, payload, settings.ActiveProvider, settings.Model, settings.ModelName, settings.Effort); err != nil {
		return fmt.Errorf("save agent settings: %w", err)
	}
	return nil
}
