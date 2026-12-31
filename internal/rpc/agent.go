package rpc

import (
	"context"
	"errors"
	"time"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"github.com/iamxvbaba/td/tlprofile"
	"go.uber.org/zap"

	"telesrv/internal/domain"
)

// AgentService is the Layer 239 agent settings boundary implemented by
// app/agent. A nil service makes the whole family fail closed with
// AGENT_UNAVAILABLE instead of reaching the unhandled-RPC trace.
type AgentService interface {
	Providers(ctx context.Context, hash int64) ([]domain.AgentProvider, int64, bool, error)
	GetSettings(ctx context.Context, userID int64) (domain.AgentSettings, error)
	EffortSupported(settings domain.AgentSettings) bool
	GetModels(ctx context.Context, userID int64, provider, query, offset string, limit int) ([]domain.AgentModel, string, error)
	Connect(ctx context.Context, userID int64, provider, key string) (domain.AgentSettings, error)
	Disconnect(ctx context.Context, userID int64, provider string) (domain.AgentSettings, error)
	SetActiveProvider(ctx context.Context, userID int64, provider string) (domain.AgentSettings, error)
	SetModel(ctx context.Context, userID int64, model string) (domain.AgentSettings, error)
	SetEffort(ctx context.Context, userID int64, effort string) (domain.AgentSettings, error)
}

const agentRatePrefix = "agent:write:"

func agentUnavailableErr() error { return tgerr.New(400, "AGENT_UNAVAILABLE") }

func agentRPCError(err error) error {
	switch {
	case errors.Is(err, domain.ErrAgentProviderInvalid):
		return tgerr.New(400, "AGENT_PROVIDER_INVALID")
	case errors.Is(err, domain.ErrAgentProviderNotConnected):
		return tgerr.New(400, "AGENT_PROVIDER_NOT_CONNECTED")
	case errors.Is(err, domain.ErrAgentKeyInvalid):
		return tgerr.New(400, "AGENT_KEY_INVALID")
	case errors.Is(err, domain.ErrAgentModelInvalid):
		return tgerr.New(400, "AGENT_MODEL_INVALID")
	case errors.Is(err, domain.ErrAgentEffortInvalid):
		return tgerr.New(400, "AGENT_EFFORT_INVALID")
	case errors.Is(err, domain.ErrAgentSettingsInvalid):
		return inputRequestInvalidErr()
	}
	return internalErr()
}

// registerAgent maps the Layer 239 agent.* family. It is called from
// registerLayer239.
func (r *Router) registerAgent(d *tlprofile.Dispatcher) {
	registerRPC[*tg.AgentGetProvidersRequest](d, tlprofile.SemanticMethodAgentGetProviders, func(ctx context.Context, req *tg.AgentGetProvidersRequest) (any, error) {
		return r.onAgentGetProviders(ctx, req)
	})
	registerRPC[*tg.AgentGetSettingsRequest](d, tlprofile.SemanticMethodAgentGetSettings, func(ctx context.Context, req *tg.AgentGetSettingsRequest) (any, error) {
		return r.onAgentGetSettings(ctx, req)
	})
	registerRPC[*tg.AgentGetModelsRequest](d, tlprofile.SemanticMethodAgentGetModels, func(ctx context.Context, req *tg.AgentGetModelsRequest) (any, error) {
		return r.onAgentGetModels(ctx, req)
	})
	registerRPC[*tg.AgentConnectRequest](d, tlprofile.SemanticMethodAgentConnect, func(ctx context.Context, req *tg.AgentConnectRequest) (any, error) {
		return r.onAgentConnect(ctx, req)
	})
	registerRPC[*tg.AgentDisconnectRequest](d, tlprofile.SemanticMethodAgentDisconnect, func(ctx context.Context, req *tg.AgentDisconnectRequest) (any, error) {
		return r.onAgentDisconnect(ctx, req)
	})
	registerRPC[*tg.AgentSetActiveProviderRequest](d, tlprofile.SemanticMethodAgentSetActiveProvider, func(ctx context.Context, req *tg.AgentSetActiveProviderRequest) (any, error) {
		return r.onAgentSetActiveProvider(ctx, req)
	})
	registerRPC[*tg.AgentSetModelRequest](d, tlprofile.SemanticMethodAgentSetModel, func(ctx context.Context, req *tg.AgentSetModelRequest) (any, error) {
		return r.onAgentSetModel(ctx, req)
	})
	registerRPC[*tg.AgentSetEffortRequest](d, tlprofile.SemanticMethodAgentSetEffort, func(ctx context.Context, req *tg.AgentSetEffortRequest) (any, error) {
		return r.onAgentSetEffort(ctx, req)
	})
}

func (r *Router) agentCaller(ctx context.Context, write bool) (int64, AgentService, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil || userID <= 0 {
		return 0, nil, internalErr()
	}
	if r.deps.Agent == nil {
		return 0, nil, agentUnavailableErr()
	}
	if write {
		if err := r.checkSIMBindRateLimit(ctx, agentRatePrefix, 120, time.Minute); err != nil {
			return 0, nil, err
		}
	}
	return userID, r.deps.Agent, nil
}

func (r *Router) onAgentGetProviders(ctx context.Context, req *tg.AgentGetProvidersRequest) (any, error) {
	_, service, err := r.agentCaller(ctx, false)
	if err != nil {
		return nil, err
	}
	hash := int64(0)
	if req != nil {
		hash = req.Hash
	}
	providers, currentHash, notModified, err := service.Providers(ctx, hash)
	if err != nil {
		r.log.Warn("agent getProviders failed", zap.Error(err))
		return nil, agentRPCError(err)
	}
	if notModified {
		return &tg.AgentProvidersNotModified{}, nil
	}
	out := &tg.AgentProviders{Hash: currentHash, Providers: make([]tg.AgentProvider, 0, len(providers))}
	for _, provider := range providers {
		tgProvider := tg.AgentProvider{
			ModelsSearchable: provider.ModelsSearchable,
			ID:               provider.ID,
			Title:            provider.Title,
			Vendor:           provider.Vendor,
			KeyURL:           provider.KeyURL,
		}
		if provider.IconEmojiID != 0 {
			tgProvider.SetIconEmojiID(provider.IconEmojiID)
		}
		out.Providers = append(out.Providers, tgProvider)
	}
	return out, nil
}

func (r *Router) onAgentGetSettings(ctx context.Context, _ *tg.AgentGetSettingsRequest) (*tg.AgentSettings, error) {
	userID, service, err := r.agentCaller(ctx, false)
	if err != nil {
		return nil, err
	}
	settings, err := service.GetSettings(ctx, userID)
	if err != nil {
		r.log.Warn("agent getSettings failed", zap.Int64("user_id", userID), zap.Error(err))
		return nil, agentRPCError(err)
	}
	return r.tgAgentSettings(service, settings), nil
}

func (r *Router) onAgentGetModels(ctx context.Context, req *tg.AgentGetModelsRequest) (*tg.AgentModels, error) {
	if req == nil {
		return nil, inputRequestInvalidErr()
	}
	userID, service, err := r.agentCaller(ctx, false)
	if err != nil {
		return nil, err
	}
	query, _ := req.GetQuery()
	offset, _ := req.GetOffset()
	models, next, err := service.GetModels(ctx, userID, req.Provider, query, offset, req.Limit)
	if err != nil {
		return nil, agentRPCError(err)
	}
	out := &tg.AgentModels{Models: make([]tg.AgentModel, 0, len(models))}
	for _, model := range models {
		item := tg.AgentModel{ID: model.ID, Name: model.Name}
		if model.Description != "" {
			item.SetDescription(model.Description)
		}
		if model.IconEmojiID != 0 {
			item.SetIconEmojiID(model.IconEmojiID)
		}
		if model.EffortSupported {
			item.SetEffortSupported(true)
		}
		out.Models = append(out.Models, item)
	}
	if next != "" {
		out.SetNextOffset(next)
	}
	return out, nil
}

func (r *Router) onAgentConnect(ctx context.Context, req *tg.AgentConnectRequest) (*tg.AgentSettings, error) {
	if req == nil {
		return nil, inputRequestInvalidErr()
	}
	userID, service, err := r.agentCaller(ctx, true)
	if err != nil {
		return nil, err
	}
	settings, err := service.Connect(ctx, userID, req.Provider, req.Key)
	if err != nil {
		return nil, agentRPCError(err)
	}
	return r.agentSettingsUpdate(ctx, service, settings), nil
}

func (r *Router) onAgentDisconnect(ctx context.Context, req *tg.AgentDisconnectRequest) (*tg.AgentSettings, error) {
	if req == nil {
		return nil, inputRequestInvalidErr()
	}
	userID, service, err := r.agentCaller(ctx, true)
	if err != nil {
		return nil, err
	}
	settings, err := service.Disconnect(ctx, userID, req.Provider)
	if err != nil {
		return nil, agentRPCError(err)
	}
	return r.agentSettingsUpdate(ctx, service, settings), nil
}

func (r *Router) onAgentSetActiveProvider(ctx context.Context, req *tg.AgentSetActiveProviderRequest) (*tg.AgentSettings, error) {
	if req == nil {
		return nil, inputRequestInvalidErr()
	}
	userID, service, err := r.agentCaller(ctx, true)
	if err != nil {
		return nil, err
	}
	settings, err := service.SetActiveProvider(ctx, userID, req.Provider)
	if err != nil {
		return nil, agentRPCError(err)
	}
	return r.agentSettingsUpdate(ctx, service, settings), nil
}

func (r *Router) onAgentSetModel(ctx context.Context, req *tg.AgentSetModelRequest) (*tg.AgentSettings, error) {
	if req == nil {
		return nil, inputRequestInvalidErr()
	}
	userID, service, err := r.agentCaller(ctx, true)
	if err != nil {
		return nil, err
	}
	settings, err := service.SetModel(ctx, userID, req.Model)
	if err != nil {
		return nil, agentRPCError(err)
	}
	return r.agentSettingsUpdate(ctx, service, settings), nil
}

func (r *Router) onAgentSetEffort(ctx context.Context, req *tg.AgentSetEffortRequest) (*tg.AgentSettings, error) {
	if req == nil {
		return nil, inputRequestInvalidErr()
	}
	userID, service, err := r.agentCaller(ctx, true)
	if err != nil {
		return nil, err
	}
	settings, err := service.SetEffort(ctx, userID, req.Effort)
	if err != nil {
		return nil, agentRPCError(err)
	}
	return r.agentSettingsUpdate(ctx, service, settings), nil
}

func (r *Router) agentSettingsUpdate(ctx context.Context, service AgentService, settings domain.AgentSettings) *tg.AgentSettings {
	out := r.tgAgentSettings(service, settings)
	if r.deps.Updates != nil || r.deps.Sessions != nil {
		r.pushUserUpdates(ctx, settings.UserID, &tg.Updates{
			Updates: []tg.UpdateClass{&tg.UpdateAgentSettings{Settings: *out}},
			Date:    int(r.clock.Now().Unix()),
		})
	}
	return out
}

func (r *Router) tgAgentSettings(service AgentService, settings domain.AgentSettings) *tg.AgentSettings {
	out := &tg.AgentSettings{Keys: make([]tg.AgentProviderKey, 0, len(settings.Keys))}
	for _, key := range settings.Keys {
		out.Keys = append(out.Keys, tg.AgentProviderKey{
			Provider: key.Provider, KeyLast4: key.KeyLast4, DateConnected: key.DateConnected,
		})
	}
	if service != nil && service.EffortSupported(settings) {
		out.SetEffortSupported(true)
	}
	if settings.ActiveProvider != "" {
		out.SetActiveProvider(settings.ActiveProvider)
	}
	if settings.Model != "" {
		out.SetModel(settings.Model)
	}
	if settings.ModelName != "" {
		out.SetModelName(settings.ModelName)
	}
	if settings.Effort != "" {
		out.SetEffort(settings.Effort)
	}
	return out
}
