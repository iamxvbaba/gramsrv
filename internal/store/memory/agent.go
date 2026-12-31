package memory

import (
	"context"
	"sync"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// AgentSettingsStore is the in-memory store.AgentSettingsStore used by tests.
type AgentSettingsStore struct {
	mu       sync.Mutex
	settings map[int64]domain.AgentSettings
}

func NewAgentSettingsStore() *AgentSettingsStore {
	return &AgentSettingsStore{settings: make(map[int64]domain.AgentSettings)}
}

var _ store.AgentSettingsStore = (*AgentSettingsStore)(nil)

func (s *AgentSettingsStore) GetAgentSettings(_ context.Context, userID int64) (domain.AgentSettings, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	settings, ok := s.settings[userID]
	if !ok {
		return domain.AgentSettings{}, false, nil
	}
	return settings.Clone(), true, nil
}

func (s *AgentSettingsStore) SaveAgentSettings(_ context.Context, settings domain.AgentSettings) error {
	if err := settings.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settings[settings.UserID] = settings.Clone()
	return nil
}
