// Package agent implements the Layer 239 agent.* settings surface.
//
// The service keeps a per-account local configuration state machine (connected
// provider key metadata, active provider, selected model, effort) and a
// deployment-configured provider/model catalog. Provider API keys are never
// stored: only their last four characters are retained for display. This
// deployment ships no model execution backend, so the catalog is empty unless
// the operator supplies one through Config.
package agent

import (
	"context"
	"errors"
	"hash/fnv"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// Config wires the service. Store is required; Providers is the configured
// provider/model catalog (copied). Clock is injectable for tests.
type Config struct {
	Store     store.AgentSettingsStore
	Providers []domain.AgentProvider
	Clock     func() time.Time
	Logger    *zap.Logger
}

// Service owns the agent settings state machine.
type Service struct {
	store     store.AgentSettingsStore
	providers []domain.AgentProvider
	byID      map[string]domain.AgentProvider
	hash      int64
	clock     func() time.Time
	log       *zap.Logger
	userLocks [64]sync.Mutex
}

func (s *Service) lockUser(userID int64) func() {
	index := int(uint64(userID) % uint64(len(s.userLocks)))
	s.userLocks[index].Lock()
	return s.userLocks[index].Unlock
}

// New builds the agent service. It returns nil without a store so a miswired
// deployment fails closed with AGENT_UNAVAILABLE.
func New(cfg Config) *Service {
	if cfg.Store == nil {
		return nil
	}
	service := &Service{
		store: cfg.Store,
		byID:  make(map[string]domain.AgentProvider, len(cfg.Providers)),
		clock: cfg.Clock,
		log:   cfg.Logger,
	}
	if service.clock == nil {
		service.clock = time.Now
	}
	if service.log == nil {
		service.log = zap.NewNop()
	}
	for _, provider := range cfg.Providers {
		if provider.ID == "" || len(provider.ID) > domain.MaxAgentProviderIDLength {
			continue
		}
		if _, exists := service.byID[provider.ID]; exists {
			continue
		}
		copied := provider
		copied.Models = append([]domain.AgentModel{}, provider.Models...)
		service.providers = append(service.providers, copied)
		service.byID[copied.ID] = copied
	}
	service.hash = agentProvidersHash(service.providers)
	return service
}

func agentProvidersHash(providers []domain.AgentProvider) int64 {
	h := fnv.New64a()
	for _, provider := range providers {
		_, _ = h.Write([]byte(provider.ID))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(provider.Title))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(provider.Vendor))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(provider.KeyURL))
		_, _ = h.Write([]byte{0})
		if provider.ModelsSearchable {
			_, _ = h.Write([]byte{1})
		} else {
			_, _ = h.Write([]byte{0})
		}
		_, _ = h.Write([]byte(strconv.FormatInt(provider.IconEmojiID, 10)))
		_, _ = h.Write([]byte{0})
		for _, model := range provider.Models {
			_, _ = h.Write([]byte(model.ID))
			_, _ = h.Write([]byte{0})
			_, _ = h.Write([]byte(model.Name))
			_, _ = h.Write([]byte{0})
			_, _ = h.Write([]byte(model.Description))
			_, _ = h.Write([]byte{0})
			_, _ = h.Write([]byte(strconv.FormatInt(model.IconEmojiID, 10)))
			_, _ = h.Write([]byte{0})
			if model.EffortSupported {
				_, _ = h.Write([]byte{1})
			} else {
				_, _ = h.Write([]byte{0})
			}
		}
	}
	return int64(h.Sum64() &^ (uint64(1) << 63))
}

func (s *Service) now() int {
	return int(s.clock().Unix())
}

// Providers returns the configured catalog and its revision hash. notModified
// is true when the caller's hash matches the current catalog.
func (s *Service) Providers(_ context.Context, hash int64) (providers []domain.AgentProvider, currentHash int64, notModified bool, err error) {
	if s == nil {
		return nil, 0, false, errors.New("agent service is not configured")
	}
	if hash != 0 && hash == s.hash {
		return nil, s.hash, true, nil
	}
	out := make([]domain.AgentProvider, 0, len(s.providers))
	for _, provider := range s.providers {
		copied := provider
		copied.Models = append([]domain.AgentModel{}, provider.Models...)
		out = append(out, copied)
	}
	return out, s.hash, false, nil
}

// GetSettings returns the account's settings, defaulting to empty.
func (s *Service) GetSettings(ctx context.Context, userID int64) (domain.AgentSettings, error) {
	if s == nil || userID <= 0 {
		return domain.AgentSettings{}, domain.ErrAgentSettingsInvalid
	}
	settings, found, err := s.store.GetAgentSettings(ctx, userID)
	if err != nil {
		return domain.AgentSettings{}, err
	}
	if !found {
		settings = domain.AgentSettings{UserID: userID, Keys: []domain.AgentProviderKey{}}
	} else if settings.Keys == nil {
		settings.Keys = []domain.AgentProviderKey{}
	}
	sort.SliceStable(settings.Keys, func(i, j int) bool {
		if settings.Keys[i].Provider == settings.Keys[j].Provider {
			return settings.Keys[i].DateConnected < settings.Keys[j].DateConnected
		}
		return settings.Keys[i].Provider < settings.Keys[j].Provider
	})
	return settings, nil
}

// EffortSupported reports whether the catalog advertises any effort-capable
// model for the active provider (or globally when no provider is active).
func (s *Service) EffortSupported(settings domain.AgentSettings) bool {
	if s == nil {
		return false
	}
	if settings.ActiveProvider != "" {
		provider, ok := s.byID[settings.ActiveProvider]
		if !ok {
			return false
		}
		if settings.Model != "" {
			for _, model := range provider.Models {
				if model.ID == settings.Model {
					return model.EffortSupported
				}
			}
		}
		for _, model := range provider.Models {
			if model.EffortSupported {
				return true
			}
		}
		return false
	}
	for _, provider := range s.providers {
		for _, model := range provider.Models {
			if model.EffortSupported {
				return true
			}
		}
	}
	return false
}

// GetModels returns one page of a provider's model catalog.
func (s *Service) GetModels(ctx context.Context, userID int64, providerID, query, offset string, limit int) ([]domain.AgentModel, string, error) {
	if s == nil || userID <= 0 {
		return nil, "", domain.ErrAgentSettingsInvalid
	}
	provider, ok := s.byID[providerID]
	if !ok {
		return nil, "", domain.ErrAgentProviderInvalid
	}
	if !provider.ModelsSearchable && strings.TrimSpace(query) != "" {
		// A provider that does not advertise searchable models still has a
		// catalog; ignore the query rather than pretending it filters.
		query = ""
	}
	if limit <= 0 {
		limit = domain.AgentDefaultModelsLimit
	}
	if limit > domain.MaxAgentModelsLimit {
		limit = domain.MaxAgentModelsLimit
	}
	start := 0
	if offset != "" {
		parsed, err := strconv.Atoi(offset)
		if err != nil || parsed < 0 {
			return nil, "", domain.ErrAgentModelInvalid
		}
		start = parsed
	}
	needle := strings.ToLower(strings.TrimSpace(query))
	models := make([]domain.AgentModel, 0, len(provider.Models))
	for _, model := range provider.Models {
		if needle != "" &&
			!strings.Contains(strings.ToLower(model.ID), needle) &&
			!strings.Contains(strings.ToLower(model.Name), needle) &&
			!strings.Contains(strings.ToLower(model.Description), needle) {
			continue
		}
		models = append(models, model)
	}
	if start >= len(models) {
		return []domain.AgentModel{}, "", nil
	}
	end := start + limit
	next := ""
	if end < len(models) {
		next = strconv.Itoa(end)
	} else {
		end = len(models)
	}
	return append([]domain.AgentModel{}, models[start:end]...), next, nil
}

func (s *Service) provider(providerID string) (domain.AgentProvider, error) {
	provider, ok := s.byID[providerID]
	if !ok || providerID == "" {
		return domain.AgentProvider{}, domain.ErrAgentProviderInvalid
	}
	return provider, nil
}

func lastFour(key string) string {
	if len(key) <= 4 {
		return ""
	}
	return key[len(key)-4:]
}

// Connect stores a provider's key metadata (never the key itself) and selects
// the provider when no active provider is set yet.
func (s *Service) Connect(ctx context.Context, userID int64, providerID, key string) (domain.AgentSettings, error) {
	if s == nil || userID <= 0 {
		return domain.AgentSettings{}, domain.ErrAgentSettingsInvalid
	}
	provider, err := s.provider(providerID)
	if err != nil {
		return domain.AgentSettings{}, err
	}
	key = strings.TrimSpace(key)
	if len(key) < 5 || len(key) > domain.MaxAgentKeyLength {
		return domain.AgentSettings{}, domain.ErrAgentKeyInvalid
	}
	unlock := s.lockUser(userID)
	defer unlock()
	settings, err := s.GetSettings(ctx, userID)
	if err != nil {
		return domain.AgentSettings{}, err
	}
	now := s.now()
	replaced := false
	for i := range settings.Keys {
		if settings.Keys[i].Provider == provider.ID {
			settings.Keys[i].KeyLast4 = lastFour(key)
			settings.Keys[i].DateConnected = now
			replaced = true
			break
		}
	}
	if !replaced {
		settings.Keys = append(settings.Keys, domain.AgentProviderKey{
			Provider: provider.ID, KeyLast4: lastFour(key), DateConnected: now,
		})
	}
	if settings.ActiveProvider == "" {
		settings.ActiveProvider = provider.ID
		settings.Model, settings.ModelName, settings.Effort = "", "", ""
	}
	if err := s.store.SaveAgentSettings(ctx, settings); err != nil {
		return domain.AgentSettings{}, err
	}
	return s.GetSettings(ctx, userID)
}

// Disconnect removes a provider's connected key and clears the active provider
// when it was the disconnected one. A provider removed or renamed in the
// deployment catalog can still be disconnected so stale key metadata does not
// become permanently stuck in the account; only malformed IDs and IDs that are
// neither configured nor stored are rejected.
func (s *Service) Disconnect(ctx context.Context, userID int64, providerID string) (domain.AgentSettings, error) {
	if s == nil || userID <= 0 {
		return domain.AgentSettings{}, domain.ErrAgentSettingsInvalid
	}
	if providerID == "" || len(providerID) > domain.MaxAgentProviderIDLength {
		return domain.AgentSettings{}, domain.ErrAgentProviderInvalid
	}
	unlock := s.lockUser(userID)
	defer unlock()
	settings, err := s.GetSettings(ctx, userID)
	if err != nil {
		return domain.AgentSettings{}, err
	}
	kept := settings.Keys[:0]
	found := false
	for _, key := range settings.Keys {
		if key.Provider == providerID {
			found = true
			continue
		}
		kept = append(kept, key)
	}
	settings.Keys = append([]domain.AgentProviderKey{}, kept...)
	_, configured := s.byID[providerID]
	if !found && !configured && settings.ActiveProvider != providerID {
		return domain.AgentSettings{}, domain.ErrAgentProviderInvalid
	}
	modified := found
	if settings.ActiveProvider == providerID {
		settings.ActiveProvider, settings.Model, settings.ModelName, settings.Effort = "", "", "", ""
		if len(settings.Keys) > 0 {
			settings.ActiveProvider = settings.Keys[0].Provider
		}
		modified = true
	}
	if !modified {
		return settings, nil
	}
	if err := s.store.SaveAgentSettings(ctx, settings); err != nil {
		return domain.AgentSettings{}, err
	}
	return s.GetSettings(ctx, userID)
}

// SetActiveProvider switches to a configured, connected provider.
func (s *Service) SetActiveProvider(ctx context.Context, userID int64, providerID string) (domain.AgentSettings, error) {
	if s == nil || userID <= 0 {
		return domain.AgentSettings{}, domain.ErrAgentSettingsInvalid
	}
	provider, err := s.provider(providerID)
	if err != nil {
		return domain.AgentSettings{}, err
	}
	unlock := s.lockUser(userID)
	defer unlock()
	settings, err := s.GetSettings(ctx, userID)
	if err != nil {
		return domain.AgentSettings{}, err
	}
	connected := false
	for _, key := range settings.Keys {
		if key.Provider == provider.ID {
			connected = true
			break
		}
	}
	if !connected {
		return domain.AgentSettings{}, domain.ErrAgentProviderNotConnected
	}
	if settings.ActiveProvider != provider.ID {
		settings.ActiveProvider = provider.ID
		settings.Model, settings.ModelName, settings.Effort = "", "", ""
	}
	if err := s.store.SaveAgentSettings(ctx, settings); err != nil {
		return domain.AgentSettings{}, err
	}
	return s.GetSettings(ctx, userID)
}

// SetModel selects a model for the active provider. When the provider advertises
// models the id must exist in its catalog.
func (s *Service) SetModel(ctx context.Context, userID int64, modelID string) (domain.AgentSettings, error) {
	if s == nil || userID <= 0 {
		return domain.AgentSettings{}, domain.ErrAgentSettingsInvalid
	}
	modelID = strings.TrimSpace(modelID)
	if modelID == "" || len(modelID) > domain.MaxAgentModelIDLength {
		return domain.AgentSettings{}, domain.ErrAgentModelInvalid
	}
	unlock := s.lockUser(userID)
	defer unlock()
	settings, err := s.GetSettings(ctx, userID)
	if err != nil {
		return domain.AgentSettings{}, err
	}
	if settings.ActiveProvider == "" {
		return domain.AgentSettings{}, domain.ErrAgentProviderNotConnected
	}
	provider, ok := s.byID[settings.ActiveProvider]
	if !ok {
		return domain.AgentSettings{}, domain.ErrAgentProviderInvalid
	}
	modelName := modelID
	if len(provider.Models) > 0 {
		found := false
		for _, model := range provider.Models {
			if model.ID == modelID {
				found = true
				if model.Name != "" {
					modelName = model.Name
				}
				break
			}
		}
		if !found {
			return domain.AgentSettings{}, domain.ErrAgentModelInvalid
		}
	}
	settings.Model = modelID
	settings.ModelName = modelName
	if !s.EffortSupported(settings) {
		settings.Effort = ""
	}
	if err := s.store.SaveAgentSettings(ctx, settings); err != nil {
		return domain.AgentSettings{}, err
	}
	return s.GetSettings(ctx, userID)
}

// SetEffort selects the reasoning effort for the active provider/model.
func (s *Service) SetEffort(ctx context.Context, userID int64, effort string) (domain.AgentSettings, error) {
	if s == nil || userID <= 0 {
		return domain.AgentSettings{}, domain.ErrAgentSettingsInvalid
	}
	effort = strings.TrimSpace(effort)
	if effort == "" || len(effort) > domain.MaxAgentEffortLength {
		return domain.AgentSettings{}, domain.ErrAgentEffortInvalid
	}
	unlock := s.lockUser(userID)
	defer unlock()
	settings, err := s.GetSettings(ctx, userID)
	if err != nil {
		return domain.AgentSettings{}, err
	}
	if settings.ActiveProvider == "" {
		return domain.AgentSettings{}, domain.ErrAgentProviderNotConnected
	}
	if !s.EffortSupported(settings) {
		return domain.AgentSettings{}, domain.ErrAgentEffortInvalid
	}
	settings.Effort = effort
	if err := s.store.SaveAgentSettings(ctx, settings); err != nil {
		return domain.AgentSettings{}, err
	}
	return s.GetSettings(ctx, userID)
}
