package domain

import "errors"

var (
	// ErrAgentSettingsInvalid reports a malformed agent settings record.
	ErrAgentSettingsInvalid = errors.New("agent settings invalid")
	// ErrAgentProviderInvalid reports an unknown or unconfigured provider.
	ErrAgentProviderInvalid = errors.New("agent provider invalid")
	// ErrAgentProviderNotConnected reports an operation whose active provider is
	// not connected for the account.
	ErrAgentProviderNotConnected = errors.New("agent provider not connected")
	// ErrAgentKeyInvalid reports an empty or oversized provider API key.
	ErrAgentKeyInvalid = errors.New("agent provider key invalid")
	// ErrAgentModelInvalid reports an unknown or malformed model id.
	ErrAgentModelInvalid = errors.New("agent model invalid")
	// ErrAgentEffortInvalid reports a malformed effort level.
	ErrAgentEffortInvalid = errors.New("agent effort invalid")
)

const (
	// MaxAgentProviderIDLength bounds a provider identifier.
	MaxAgentProviderIDLength = 64
	// MaxAgentKeyLength bounds a submitted provider API key.
	MaxAgentKeyLength = 4096
	// MaxAgentModelIDLength bounds a model identifier.
	MaxAgentModelIDLength = 128
	// MaxAgentEffortLength bounds an effort identifier.
	MaxAgentEffortLength = 64
	// MaxAgentModelsLimit bounds one agent.getModels page.
	MaxAgentModelsLimit = 100
	// AgentDefaultModelsLimit is the default agent.getModels page size.
	AgentDefaultModelsLimit = 20
)

// AgentProviderKey is one connected provider key as projected by
// agent.providerKey. The secret key is never stored or returned; only its last
// four characters are kept for display.
type AgentProviderKey struct {
	Provider      string
	KeyLast4      string
	DateConnected int
}

// AgentModel is one model advertised by a configured agent provider.
type AgentModel struct {
	ID              string
	Name            string
	Description     string
	IconEmojiID     int64
	EffortSupported bool
}

// AgentProvider is one configured agent provider (agent.provider) plus its
// model catalog. The model list is server-side configuration, not part of the
// agentProvider wire object.
type AgentProvider struct {
	ID               string
	Title            string
	Vendor           string
	KeyURL           string
	IconEmojiID      int64
	ModelsSearchable bool
	Models           []AgentModel
}

// AgentSettings is the per-account Layer 239 agent configuration projected as
// agent.settings.
type AgentSettings struct {
	UserID         int64
	Keys           []AgentProviderKey
	ActiveProvider string
	Model          string
	ModelName      string
	Effort         string
}

// Clone returns a deep copy, normalizing nil slices to empty ones.
func (s AgentSettings) Clone() AgentSettings {
	out := s
	out.Keys = append([]AgentProviderKey{}, s.Keys...)
	return out
}

// Validate enforces the invariants every store backend relies on.
func (s AgentSettings) Validate() error {
	if s.UserID <= 0 {
		return ErrAgentSettingsInvalid
	}
	if len(s.ActiveProvider) > MaxAgentProviderIDLength || len(s.Model) > MaxAgentModelIDLength ||
		len(s.ModelName) > MaxAgentModelIDLength || len(s.Effort) > MaxAgentEffortLength {
		return ErrAgentSettingsInvalid
	}
	if len(s.Keys) > 64 {
		return ErrAgentSettingsInvalid
	}
	for _, key := range s.Keys {
		if key.Provider == "" || len(key.Provider) > MaxAgentProviderIDLength || len(key.KeyLast4) > 8 || key.DateConnected < 0 {
			return ErrAgentSettingsInvalid
		}
	}
	return nil
}
