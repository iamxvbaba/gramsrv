package rpc

import (
	"context"
	"errors"

	"github.com/iamxvbaba/td/tg"

	"github.com/iamxvbaba/td/tlprofile"
	"telesrv/internal/domain"
)

// registerBots registers the bots.* RPC handlers.
//
// Permission semantics (official access matrix):
//   - setBotCommands/getBotCommands/resetBotCommands/setBotMenuButton/getBotMenuButton:
//     only the bot itself (the caller must be a bot account).
//   - setBotInfo/getBotInfo: the owner sets it on the bot's behalf via bot:InputUser, or the bot
//     itself (without the bot parameter).
//
// Scoped commands/language buckets and per-user menu button overrides are persisted via
// the optional extension interfaces below (app/bots.Service implements them). Metadata
// writes bump bot_info_version inside the service's transaction; after a command change
// bots_hooks.PushBotScopedCommandsChanged pushes updateBotCommands to the relevant online
// users (fan-out capped at 100, no pts), and offline/over-cap users recover via the version
// bump / next fetch as a fallback.
type botScopedCommandsService interface {
	SetBotCommandsForScope(ctx context.Context, botUserID int64, scope domain.BotCommandScope, commands []domain.BotCommand) (int, error)
	GetBotCommandsForScope(ctx context.Context, botUserID int64, scope domain.BotCommandScope) ([]domain.BotCommand, error)
}

type botMenuButtonForUserService interface {
	SetBotMenuButtonForUser(ctx context.Context, botUserID, userID int64, button domain.BotMenuButton) (int, error)
	GetBotMenuButtonForUser(ctx context.Context, botUserID, userID int64) (domain.BotMenuButton, error)
}

func (r *Router) registerBots(d *tlprofile.Dispatcher) {
	registerRPC[*tg.BotsSendCustomRequestRequest](d, tlprofile.SemanticMethodBotsSendCustomRequest, func(ctx context.Context, layerRequest *tg.BotsSendCustomRequestRequest) (any, error) {
		return r.onBotsSendCustomRequest(ctx, layerRequest)
	})
	registerRPC[*tg.BotsAnswerWebhookJSONQueryRequest](d, tlprofile.SemanticMethodBotsAnswerWebhookJSONQuery, func(ctx context.Context, layerRequest *tg.BotsAnswerWebhookJSONQueryRequest) (any, error) {
		return r.onBotsAnswerWebhookJSONQuery(ctx, layerRequest)
	})
	registerRPC[*tg.BotsSetBotBroadcastDefaultAdminRightsRequest](d, tlprofile.SemanticMethodBotsSetBotBroadcastDefaultAdminRights, func(ctx context.Context, layerRequest *tg.BotsSetBotBroadcastDefaultAdminRightsRequest) (any, error) {
		return r.onBotsSetBotBroadcastDefaultAdminRights(ctx, layerRequest.
			AdminRights)
	})
	registerRPC[*tg.BotsSetBotGroupDefaultAdminRightsRequest](d, tlprofile.SemanticMethodBotsSetBotGroupDefaultAdminRights, func(ctx context.Context, layerRequest *tg.BotsSetBotGroupDefaultAdminRightsRequest) (any, error) {
		return r.onBotsSetBotGroupDefaultAdminRights(ctx, layerRequest.
			AdminRights)
	})
	registerRPC[*tg.BotsSetBotCommandsRequest](d, tlprofile.SemanticMethodBotsSetBotCommands, func(ctx context.Context, layerRequest *tg.BotsSetBotCommandsRequest) (any, error) {
		return r.onBotsSetBotCommands(ctx, layerRequest)
	})
	registerRPC[*tg.BotsResetBotCommandsRequest](d, tlprofile.SemanticMethodBotsResetBotCommands, func(ctx context.Context, layerRequest *tg.BotsResetBotCommandsRequest) (any, error) {
		return r.onBotsResetBotCommands(ctx, layerRequest)
	})
	registerRPC[*tg.BotsGetBotCommandsRequest](d, tlprofile.SemanticMethodBotsGetBotCommands, func(ctx context.Context, layerRequest *tg.BotsGetBotCommandsRequest) (any, error) {
		return r.onBotsGetBotCommands(ctx, layerRequest)
	})
	registerRPC[*tg.BotsSetBotInfoRequest](d, tlprofile.SemanticMethodBotsSetBotInfo, func(ctx context.Context, layerRequest *tg.BotsSetBotInfoRequest) (any, error) {
		return r.onBotsSetBotInfo(ctx, layerRequest)
	})
	registerRPC[*tg.BotsGetBotInfoRequest](d, tlprofile.SemanticMethodBotsGetBotInfo, func(ctx context.Context, layerRequest *tg.BotsGetBotInfoRequest) (any, error) {
		return r.onBotsGetBotInfo(ctx, layerRequest)
	})
	registerRPC[*tg.BotsSetBotMenuButtonRequest](d, tlprofile.SemanticMethodBotsSetBotMenuButton, func(ctx context.Context, layerRequest *tg.BotsSetBotMenuButtonRequest) (any, error) {
		return r.onBotsSetBotMenuButton(ctx, layerRequest)
	})
	registerRPC[*tg.BotsGetBotMenuButtonRequest](d, tlprofile.SemanticMethodBotsGetBotMenuButton, func(ctx context.Context, layerRequest *tg.BotsGetBotMenuButtonRequest) (any, error) {
		return r.onBotsGetBotMenuButton(ctx, layerRequest.
			UserID)
	})
	registerRPC[*tg.BotsReorderUsernamesRequest](d, tlprofile.SemanticMethodBotsReorderUsernames, func(ctx context.Context, layerRequest *tg.BotsReorderUsernamesRequest) (any, error) {
		return r.onBotsReorderUsernames(ctx, layerRequest)
	})
	registerRPC[*tg.BotsToggleUsernameRequest](d, tlprofile.SemanticMethodBotsToggleUsername, func(ctx context.Context, layerRequest *tg.BotsToggleUsernameRequest) (any, error) {
		return r.onBotsToggleUsername(ctx, layerRequest)
	})
	registerRPC[*tg.BotsCanSendMessageRequest](d, tlprofile.SemanticMethodBotsCanSendMessage, func(ctx context.Context, layerRequest *tg.BotsCanSendMessageRequest) (any, error) {
		return r.onBotsCanSendMessage(ctx, layerRequest.
			Bot)
	})
	registerRPC[*tg.BotsAllowSendMessageRequest](d, tlprofile.SemanticMethodBotsAllowSendMessage, func(ctx context.Context, layerRequest *tg.BotsAllowSendMessageRequest) (any, error) {
		return r.onBotsAllowSendMessage(ctx, layerRequest.
			Bot)
	})
	registerRPC[*tg.BotsInvokeWebViewCustomMethodRequest](d, tlprofile.SemanticMethodBotsInvokeWebViewCustomMethod, func(ctx context.Context, layerRequest *tg.BotsInvokeWebViewCustomMethodRequest) (any, error) {
		return r.onBotsInvokeWebViewCustomMethod(ctx, layerRequest)
	})
	registerRPC[*tg.BotsGetPopularAppBotsRequest](d, tlprofile.SemanticMethodBotsGetPopularAppBots, func(ctx context.Context, layerRequest *tg.BotsGetPopularAppBotsRequest) (any, error) {
		return r.onBotsGetPopularAppBots(ctx, layerRequest)
	})
	registerRPC[*tg.BotsAddPreviewMediaRequest](d, tlprofile.SemanticMethodBotsAddPreviewMedia, func(ctx context.Context, layerRequest *tg.BotsAddPreviewMediaRequest) (any, error) {
		return r.onBotsAddPreviewMedia(ctx, layerRequest)
	})
	registerRPC[*tg.BotsEditPreviewMediaRequest](d, tlprofile.SemanticMethodBotsEditPreviewMedia, func(ctx context.Context, layerRequest *tg.BotsEditPreviewMediaRequest) (any, error) {
		return r.onBotsEditPreviewMedia(ctx, layerRequest)
	})
	registerRPC[*tg.BotsDeletePreviewMediaRequest](d, tlprofile.SemanticMethodBotsDeletePreviewMedia, func(ctx context.Context, layerRequest *tg.BotsDeletePreviewMediaRequest) (any, error) {
		return r.onBotsDeletePreviewMedia(ctx, layerRequest)
	})
	registerRPC[*tg.BotsReorderPreviewMediasRequest](d, tlprofile.SemanticMethodBotsReorderPreviewMedias, func(ctx context.Context, layerRequest *tg.BotsReorderPreviewMediasRequest) (any, error) {
		return r.onBotsReorderPreviewMedias(ctx, layerRequest)
	})
	registerRPC[*tg.BotsGetPreviewInfoRequest](d, tlprofile.SemanticMethodBotsGetPreviewInfo, func(ctx context.Context, layerRequest *tg.BotsGetPreviewInfoRequest) (any, error) {
		return r.onBotsGetPreviewInfo(ctx, layerRequest)
	})
	registerRPC[*tg.BotsGetPreviewMediasRequest](d, tlprofile.SemanticMethodBotsGetPreviewMedias, func(ctx context.Context, layerRequest *tg.BotsGetPreviewMediasRequest) (any, error) {
		return r.onBotsGetPreviewMedias(ctx, layerRequest.
			Bot)
	})
	registerRPC[*tg.BotsUpdateUserEmojiStatusRequest](d, tlprofile.SemanticMethodBotsUpdateUserEmojiStatus, func(ctx context.Context, layerRequest *tg.BotsUpdateUserEmojiStatusRequest) (any, error) {
		return r.onBotsUpdateUserEmojiStatus(ctx, layerRequest)
	})
	registerRPC[*tg.BotsToggleUserEmojiStatusPermissionRequest](d, tlprofile.SemanticMethodBotsToggleUserEmojiStatusPermission, func(ctx context.Context, layerRequest *tg.BotsToggleUserEmojiStatusPermissionRequest) (any, error) {
		return r.onBotsToggleUserEmojiStatusPermission(ctx, layerRequest)
	})
	registerRPC[*tg.BotsCheckDownloadFileParamsRequest](d, tlprofile.SemanticMethodBotsCheckDownloadFileParams, func(ctx context.Context, layerRequest *tg.BotsCheckDownloadFileParamsRequest) (any, error) {
		return r.onBotsCheckDownloadFileParams(ctx, layerRequest)
	})
	registerRPC[*tg.BotsGetAdminedBotsRequest](d, tlprofile.SemanticMethodBotsGetAdminedBots, func(ctx context.Context, layerRequest *tg.BotsGetAdminedBotsRequest) (any, error) {
		return r.onBotsGetAdminedBots(ctx)
	})
	registerRPC[*tg.BotsUpdateStarRefProgramRequest](d, tlprofile.SemanticMethodBotsUpdateStarRefProgram, func(ctx context.Context, layerRequest *tg.BotsUpdateStarRefProgramRequest) (any, error) {
		return r.onBotsUpdateStarRefProgram(ctx, layerRequest)
	})
	registerRPC[*tg.BotsSetCustomVerificationRequest](d, tlprofile.SemanticMethodBotsSetCustomVerification, func(ctx context.Context, layerRequest *tg.BotsSetCustomVerificationRequest) (any, error) {
		return r.onBotsSetCustomVerification(ctx, layerRequest)
	})
	registerRPC[*tg.BotsGetBotRecommendationsRequest](d, tlprofile.SemanticMethodBotsGetBotRecommendations, func(ctx context.Context, layerRequest *tg.BotsGetBotRecommendationsRequest) (any, error) {
		return r.onBotsGetBotRecommendations(ctx, layerRequest.
			Bot)
	})
	registerRPC[*tg.BotsCheckUsernameRequest](d, tlprofile.SemanticMethodBotsCheckUsername, func(ctx context.Context, layerRequest *tg.BotsCheckUsernameRequest) (any, error) {
		return r.onBotsCheckUsername(ctx, layerRequest)
	})
	registerRPC[*tg.BotsCreateBotRequest](d, tlprofile.SemanticMethodBotsCreateBot, func(ctx context.Context, layerRequest *tg.BotsCreateBotRequest) (any, error) {
		return r.onBotsCreateBot(ctx, layerRequest)
	})
	registerRPC[*tg.BotsExportBotTokenRequest](d, tlprofile.SemanticMethodBotsExportBotToken, func(ctx context.Context, layerRequest *tg.BotsExportBotTokenRequest) (any, error) {
		return r.onBotsExportBotToken(ctx, layerRequest)
	})
	registerRPC[*tg.BotsRequestWebViewButtonRequest](d, tlprofile.SemanticMethodBotsRequestWebViewButton, func(ctx context.Context, layerRequest *tg.BotsRequestWebViewButtonRequest) (any, error) {
		return r.onBotsRequestWebViewButton(ctx, layerRequest)
	})
	registerRPC[*tg.BotsGetRequestedWebViewButtonRequest](d, tlprofile.SemanticMethodBotsGetRequestedWebViewButton, func(ctx context.Context, layerRequest *tg.BotsGetRequestedWebViewButtonRequest) (any, error) {
		return r.onBotsGetRequestedWebViewButton(ctx, layerRequest)
	})
	registerRPC[*tg.BotsGetAccessSettingsRequest](d, tlprofile.SemanticMethodBotsGetAccessSettings, func(ctx context.Context, layerRequest *tg.BotsGetAccessSettingsRequest) (

		// P3: startBot deep link + inline callback loop.
		any, error) {
		return r.onBotsGetAccessSettings(ctx, layerRequest.
			Bot)
	})
	registerRPC[*tg.BotsEditAccessSettingsRequest](d, tlprofile.SemanticMethodBotsEditAccessSettings, func(ctx context.Context, layerRequest *tg.BotsEditAccessSettingsRequest) (any, error) {
		return r.onBotsEditAccessSettings(ctx, layerRequest)
	})
	registerRPC[*tg.MessagesStartBotRequest](d, tlprofile.SemanticMethodMessagesStartBot, func(ctx context.Context, layerRequest *tg.MessagesStartBotRequest) (any, error) {
		return r.onMessagesStartBot(ctx, layerRequest)
	})
	registerRPC[*tg.MessagesGetBotCallbackAnswerRequest](d, tlprofile.SemanticMethodMessagesGetBotCallbackAnswer, func(ctx context.Context, layerRequest *tg.MessagesGetBotCallbackAnswerRequest) (any, error) {
		return r.onMessagesGetBotCallbackAnswer(ctx, layerRequest)
	})
	registerRPC[*tg.MessagesSetBotCallbackAnswerRequest](d, tlprofile.SemanticMethodMessagesSetBotCallbackAnswer, func(ctx context.Context, layerRequest *tg.MessagesSetBotCallbackAnswerRequest) (any, error) {
		return r.onMessagesSetBotCallbackAnswer(ctx, layerRequest)
	})
	registerRPC[*tg.MessagesGetInlineBotResultsRequest](d, tlprofile.SemanticMethodMessagesGetInlineBotResults, func(ctx context.Context, layerRequest *tg.MessagesGetInlineBotResultsRequest) (any, error) {
		return r.onMessagesGetInlineBotResults(ctx, layerRequest)
	})
	registerRPC[*tg.MessagesSetInlineBotResultsRequest](d, tlprofile.SemanticMethodMessagesSetInlineBotResults, func(ctx context.Context, layerRequest *tg.MessagesSetInlineBotResultsRequest) (any, error) {
		return r.onMessagesSetInlineBotResults(ctx, layerRequest)
	})
	registerRPC[*tg.MessagesSendInlineBotResultRequest](d, tlprofile.SemanticMethodMessagesSendInlineBotResult, func(ctx context.Context, layerRequest *tg.MessagesSendInlineBotResultRequest) (any, error) {
		return r.onMessagesSendInlineBotResult(ctx, layerRequest)
	})
	registerRPC[*tg.MessagesSavePreparedInlineMessageRequest](d, tlprofile.SemanticMethodMessagesSavePreparedInlineMessage, func(ctx context.Context, layerRequest *tg.MessagesSavePreparedInlineMessageRequest) (any, error) {
		return r.onMessagesSavePreparedInlineMessage(ctx, layerRequest)
	})
	registerRPC[*tg.MessagesEditInlineBotMessageRequest](d, tlprofile.SemanticMethodMessagesEditInlineBotMessage, func(ctx context.Context, layerRequest *tg.MessagesEditInlineBotMessageRequest) (any, error) {
		return r.onMessagesEditInlineBotMessage(ctx, layerRequest)
	})
	registerRPC[*tg.MessagesSetBotShippingResultsRequest](d, tlprofile.SemanticMethodMessagesSetBotShippingResults, func(ctx context.Context, layerRequest *tg.MessagesSetBotShippingResultsRequest) (any, error) {
		return r.onMessagesSetBotShippingResults(ctx, layerRequest)
	})
	registerRPC[*tg.MessagesSetBotPrecheckoutResultsRequest](d, tlprofile.SemanticMethodMessagesSetBotPrecheckoutResults, func(ctx context.Context,

		// callerBotID validates that the caller itself is a bot account and returns its user_id (for bot-only RPCs).
		layerRequest *tg.MessagesSetBotPrecheckoutResultsRequest) (any, error) {
		return r.onMessagesSetBotPrecheckoutResults(ctx, layerRequest)
	})
}

func (r *Router) callerBotID(ctx context.Context) (int64, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return 0, internalErr()
	}
	if r.deps.Bots == nil || userID == 0 {
		return 0, userBotRequiredErr()
	}
	if _, found, err := r.deps.Bots.BotInfo(ctx, userID); err != nil {
		return 0, internalErr()
	} else if !found {
		return 0, userBotRequiredErr()
	}
	return userID, nil
}

func (r *Router) onBotsGetAdminedBots(ctx context.Context) ([]tg.UserClass, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	if r.deps.Bots == nil {
		return []tg.UserClass{}, nil
	}
	bots, err := r.deps.Bots.ListOwnedBots(ctx, userID)
	if err != nil {
		return nil, internalErr()
	}
	return r.tgUsersForViewer(userID, bots), nil
}

func (r *Router) onBotsCheckUsername(ctx context.Context, req *tg.BotsCheckUsernameRequest) (bool, error) {
	if req == nil {
		return false, usernameInvalidErr()
	}
	// Additional bot usernames have distinct ownership/lifecycle semantics.
	if req.Additional || req.Flags.Has(0) {
		return false, methodInvalidErr()
	}
	username := req.Username
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if r.deps.Bots == nil {
		return false, internalErr()
	}
	ok, err := r.deps.Bots.CheckUsername(ctx, userID, username)
	if err != nil {
		return false, botUsernameErr(err)
	}
	return ok, nil
}

func (r *Router) onBotsCreateBot(ctx context.Context, req *tg.BotsCreateBotRequest) (tg.UserClass, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	if r.deps.Bots == nil {
		return nil, internalErr()
	}
	if err := r.validateBotManager(ctx, userID, req.ManagerID); err != nil {
		return nil, err
	}
	u, _, err := r.deps.Bots.CreateBot(ctx, userID, req.Name, req.Username)
	if err != nil {
		return nil, createBotErr(err)
	}
	return r.tgUser(u), nil
}

func (r *Router) validateBotManager(ctx context.Context, currentUserID int64, manager tg.InputUserClass) error {
	if manager == nil || r.deps.Bots == nil {
		return managerPermissionMissingErr()
	}
	u, found, err := r.userFromInput(ctx, currentUserID, manager)
	if err != nil || !found {
		return managerPermissionMissingErr()
	}
	if _, found, err := r.deps.Bots.BotInfo(ctx, u.ID); err != nil {
		return internalErr()
	} else if !found {
		return managerPermissionMissingErr()
	}
	return nil
}

func (r *Router) onBotsExportBotToken(ctx context.Context, req *tg.BotsExportBotTokenRequest) (*tg.BotsExportedBotToken, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	if r.deps.Bots == nil {
		return nil, internalErr()
	}
	target, found, err := r.userFromInput(ctx, userID, req.Bot)
	if err != nil || !found {
		return nil, botInvalidErr()
	}
	token, err := r.deps.Bots.ExportBotToken(ctx, userID, target.ID, req.Revoke)
	if err != nil {
		if errors.Is(err, domain.ErrBotSessionsNotRevoked) && token != "" {
			return &tg.BotsExportedBotToken{Token: token}, nil
		}
		return nil, exportBotTokenErr(err)
	}
	return &tg.BotsExportedBotToken{Token: token}, nil
}

func (r *Router) domainBotCommandScope(ctx context.Context, callerUserID int64, scope tg.BotCommandScopeClass, langCode string) (domain.BotCommandScope, error) {
	out := domain.BotCommandScope{LangCode: langCode}
	switch s := scope.(type) {
	case nil, *tg.BotCommandScopeDefault:
		out.Kind = domain.BotCommandScopeKindDefault
	case *tg.BotCommandScopeUsers:
		out.Kind = domain.BotCommandScopeKindUsers
	case *tg.BotCommandScopeChats:
		out.Kind = domain.BotCommandScopeKindChats
	case *tg.BotCommandScopeChatAdmins:
		out.Kind = domain.BotCommandScopeKindChatAdmins
	case *tg.BotCommandScopePeer:
		if s == nil {
			return domain.BotCommandScope{}, peerIDInvalidErr()
		}
		peer, err := r.checkedDomainPeerFromInputPeer(ctx, callerUserID, s.Peer)
		if err != nil {
			return domain.BotCommandScope{}, err
		}
		if err := r.validateBotCommandScopePeer(ctx, callerUserID, peer); err != nil {
			return domain.BotCommandScope{}, err
		}
		out.Kind, out.Peer = domain.BotCommandScopeKindPeer, peer
	case *tg.BotCommandScopePeerAdmins:
		if s == nil {
			return domain.BotCommandScope{}, peerIDInvalidErr()
		}
		peer, err := r.checkedDomainPeerFromInputPeer(ctx, callerUserID, s.Peer)
		if err != nil {
			return domain.BotCommandScope{}, err
		}
		if err := r.validateBotCommandScopePeer(ctx, callerUserID, peer); err != nil {
			return domain.BotCommandScope{}, err
		}
		out.Kind, out.Peer = domain.BotCommandScopeKindPeerAdmins, peer
	case *tg.BotCommandScopePeerUser:
		if s == nil {
			return domain.BotCommandScope{}, peerIDInvalidErr()
		}
		peer, err := r.checkedDomainPeerFromInputPeer(ctx, callerUserID, s.Peer)
		if err != nil {
			return domain.BotCommandScope{}, err
		}
		if err := r.validateBotCommandScopePeer(ctx, callerUserID, peer); err != nil {
			return domain.BotCommandScope{}, err
		}
		target, found, err := r.userFromInput(ctx, callerUserID, s.UserID)
		if err != nil {
			return domain.BotCommandScope{}, internalErr()
		}
		if !found {
			return domain.BotCommandScope{}, userIDInvalidErr()
		}
		out.Kind, out.Peer, out.UserID = domain.BotCommandScopeKindPeerUser, peer, target.ID
	default:
		return domain.BotCommandScope{}, botCommandInvalidErr()
	}
	normalized, ok := domain.NormalizeBotCommandScope(out)
	if !ok {
		return domain.BotCommandScope{}, botCommandInvalidErr()
	}
	return normalized, nil
}

func (r *Router) validateBotCommandScopePeer(ctx context.Context, callerUserID int64, peer domain.Peer) error {
	switch peer.Type {
	case domain.PeerTypeUser:
		if peer.ID <= 0 || r.deps.Users == nil {
			return peerIDInvalidErr()
		}
		u, found, err := r.deps.Users.ByID(ctx, callerUserID, peer.ID)
		if err != nil {
			return internalErr()
		}
		if !found || u.ID == 0 || u.Deleted {
			return peerIDInvalidErr()
		}
		return nil
	case domain.PeerTypeChannel:
		if peer.ID <= 0 || r.deps.Channels == nil {
			return peerIDInvalidErr()
		}
		if _, err := r.deps.Channels.ResolveChannel(ctx, callerUserID, peer.ID); err != nil {
			return peerIDInvalidErr()
		}
		return nil
	default:
		return peerIDInvalidErr()
	}
}

func (r *Router) setBotCommandsForScope(ctx context.Context, botID int64, scope domain.BotCommandScope, commands []domain.BotCommand) error {
	if scope.IsDefault() {
		_, err := r.deps.Bots.SetBotCommands(ctx, botID, commands)
		return err
	}
	svc, ok := r.deps.Bots.(botScopedCommandsService)
	if !ok {
		return botCommandInvalidErr()
	}
	_, err := svc.SetBotCommandsForScope(ctx, botID, scope, commands)
	return err
}

func (r *Router) getBotCommandsForScope(ctx context.Context, botID int64, scope domain.BotCommandScope) ([]domain.BotCommand, error) {
	if scope.IsDefault() {
		return r.deps.Bots.GetBotCommands(ctx, botID)
	}
	svc, ok := r.deps.Bots.(botScopedCommandsService)
	if !ok {
		return nil, botCommandInvalidErr()
	}
	return svc.GetBotCommandsForScope(ctx, botID, scope)
}

func (r *Router) onBotsSetBotCommands(ctx context.Context, req *tg.BotsSetBotCommandsRequest) (bool, error) {
	botID, err := r.callerBotID(ctx)
	if err != nil {
		return false, err
	}
	scope, err := r.domainBotCommandScope(ctx, botID, req.Scope, req.LangCode)
	if err != nil {
		return false, err
	}
	if err := r.setBotCommandsForScope(ctx, botID, scope, domainBotCommands(req.Commands)); err != nil {
		return false, setBotCommandsErr(err)
	}
	r.invalidateChannelFullBotInfoCache()
	r.invalidateRPCProjectionForUser(botID)
	return true, nil
}

func (r *Router) onBotsResetBotCommands(ctx context.Context, req *tg.BotsResetBotCommandsRequest) (bool, error) {
	botID, err := r.callerBotID(ctx)
	if err != nil {
		return false, err
	}
	scope, err := r.domainBotCommandScope(ctx, botID, req.Scope, req.LangCode)
	if err != nil {
		return false, err
	}
	if err := r.setBotCommandsForScope(ctx, botID, scope, nil); err != nil {
		return false, setBotCommandsErr(err)
	}
	r.invalidateChannelFullBotInfoCache()
	r.invalidateRPCProjectionForUser(botID)
	return true, nil
}

func (r *Router) onBotsGetBotCommands(ctx context.Context, req *tg.BotsGetBotCommandsRequest) ([]tg.BotCommand, error) {
	botID, err := r.callerBotID(ctx)
	if err != nil {
		return nil, err
	}
	scope, err := r.domainBotCommandScope(ctx, botID, req.Scope, req.LangCode)
	if err != nil {
		return nil, err
	}
	commands, err := r.getBotCommandsForScope(ctx, botID, scope)
	if err != nil {
		return nil, setBotCommandsErr(err)
	}
	return tgBotCommands(commands), nil
}

// resolveBotInfoTarget resolves the target bot of setBotInfo/getBotInfo: with a bot parameter ->
// the owner is validated against that bot; without -> the caller itself must be a bot.
func (r *Router) resolveBotInfoTarget(ctx context.Context, bot tg.InputUserClass, hasBot bool) (int64, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return 0, internalErr()
	}
	if r.deps.Bots == nil {
		return 0, userBotInvalidErr()
	}
	if hasBot && bot != nil {
		target, found, err := r.userFromInput(ctx, userID, bot)
		if err != nil || !found {
			return 0, botInvalidErr()
		}
		owns, err := r.deps.Bots.OwnsBot(ctx, userID, target.ID)
		if err != nil {
			return 0, internalErr()
		}
		if !owns {
			return 0, botInvalidErr()
		}
		return target.ID, nil
	}
	// No bot parameter: the caller must be the bot itself.
	if _, found, err := r.deps.Bots.BotInfo(ctx, userID); err != nil {
		return 0, internalErr()
	} else if !found {
		return 0, userBotInvalidErr()
	}
	return userID, nil
}

func (r *Router) onBotsSetBotInfo(ctx context.Context, req *tg.BotsSetBotInfoRequest) (bool, error) {
	bot, hasBot := req.GetBot()
	botID, err := r.resolveBotInfoTarget(ctx, bot, hasBot)
	if err != nil {
		return false, err
	}
	// Non-empty lang_code: the localized name/about/description is accepted but not stored (otherwise it would write through to the global columns).
	if req.LangCode != "" {
		return true, nil
	}
	var upd domain.BotInfoUpdate
	if name, ok := req.GetName(); ok {
		upd.SetName, upd.Name = true, name
	}
	if about, ok := req.GetAbout(); ok {
		upd.SetAbout, upd.About = true, about
	}
	if description, ok := req.GetDescription(); ok {
		upd.SetDescription, upd.Description = true, description
	}
	if photoInput, ok := req.GetDescriptionPhoto(); ok {
		if _, empty := photoInput.(*tg.InputPhotoEmpty); empty || photoInput == nil {
			upd.SetDescriptionPhoto = true
		} else {
			photo, found, err := r.inputPhotoWithAccess(ctx, photoInput)
			if err != nil {
				return false, internalErr()
			}
			if !found {
				return false, photoInvalidErr()
			}
			upd.SetDescriptionPhoto, upd.DescriptionPhoto = true, &photo
		}
	}
	if documentInput, ok := req.GetDescriptionDocument(); ok {
		if _, empty := documentInput.(*tg.InputDocumentEmpty); empty || documentInput == nil {
			upd.SetDescriptionDocument = true
		} else {
			document, found, err := r.inputDocumentWithAccess(ctx, documentInput)
			if err != nil {
				return false, internalErr()
			}
			if !found {
				return false, documentInvalidErr()
			}
			upd.SetDescriptionDocument, upd.DescriptionDocument = true, &document
		}
	}
	if !upd.SetName && !upd.SetAbout && !upd.SetDescription && !upd.SetDescriptionPhoto && !upd.SetDescriptionDocument {
		return true, nil
	}
	if _, err := r.deps.Bots.SetBotInfo(ctx, botID, upd); err != nil {
		return false, setBotInfoErr(err)
	}
	r.invalidateChannelFullBotInfoCache()
	r.invalidateRPCProjectionForUser(botID)
	return true, nil
}

func (r *Router) onBotsGetBotInfo(ctx context.Context, req *tg.BotsGetBotInfoRequest) (*tg.BotsBotInfo, error) {
	bot, hasBot := req.GetBot()
	botID, err := r.resolveBotInfoTarget(ctx, bot, hasBot)
	if err != nil {
		return nil, err
	}
	name, about, description, err := r.deps.Bots.GetBotInfo(ctx, botID)
	if err != nil {
		return nil, internalErr()
	}
	return &tg.BotsBotInfo{Name: name, About: about, Description: description}, nil
}

// onBotsSetBotSettings handles bots.setBotSettings (Layer 235): the capability/
// profile flags are written to the bot's stored profile and projected onto the
// returned User (and, on the next getUsers/getFullUser, user.flags2). The bot
// may target itself (no bot parameter) or its owner may target a managed bot;
// any other caller is rejected with BOT_INVALID (non-owner) or USER_BOT_INVALID
// (caller not a bot and no target).
func (r *Router) onBotsSetBotSettings(ctx context.Context, req *tg.BotsSetBotSettingsRequest) (tg.UserClass, error) {
	if req == nil || r.deps.Bots == nil {
		return nil, botInvalidErr()
	}
	bot, hasBot := req.GetBot()
	botID, err := r.resolveBotInfoTarget(ctx, bot, hasBot)
	if err != nil {
		return nil, err
	}
	var upd domain.BotSettingsUpdate
	if v, ok := req.GetInlineMode(); ok {
		upd.SetInlineMode, upd.InlineMode = true, v
	}
	if v, ok := req.GetInlinePlaceholder(); ok {
		upd.SetInlinePlaceholder, upd.InlinePlaceholder = true, v
	}
	if v, ok := req.GetInlineGeo(); ok {
		upd.SetInlineGeo, upd.InlineGeo = true, v
	}
	if v, ok := req.GetInlineFeedback(); ok {
		upd.SetInlineFeedback, upd.InlineFeedback = true, v
	}
	if v, ok := req.GetNochats(); ok {
		upd.SetNochats, upd.Nochats = true, v
	}
	if v, ok := req.GetChatHistory(); ok {
		upd.SetChatHistory, upd.ChatHistory = true, v
	}
	if v, ok := req.GetBusiness(); ok {
		upd.SetBusiness, upd.Business = true, v
	}
	if v, ok := req.GetCanManageBots(); ok {
		upd.SetCanManageBots, upd.CanManageBots = true, v
	}
	if v, ok := req.GetGuestchat(); ok {
		upd.SetGuestchat, upd.Guestchat = true, v
	}
	if v, ok := req.GetGuard(); ok {
		upd.SetGuard, upd.Guard = true, v
	}
	if v, ok := req.GetForumView(); ok {
		upd.SetForumView, upd.ForumView = true, v
	}
	if v, ok := req.GetForumCanManageTopics(); ok {
		upd.SetForumCanManageTopics, upd.ForumCanManageTopics = true, v
	}
	if v, ok := req.GetForumSidebar(); ok {
		upd.SetForumSidebar, upd.ForumSidebar = true, v
	}
	if v, ok := req.GetBotToBotCommunicationMode(); ok {
		upd.SetBotToBotCommunicationMode, upd.BotToBotCommunicationMode = true, v
	}
	if v, ok := req.GetCallbackMode(); ok {
		upd.SetCallbackMode, upd.CallbackMode = true, v
	}
	if _, err := r.deps.Bots.SetBotSettings(ctx, botID, upd); err != nil {
		return nil, setBotSettingsErr(err)
	}
	r.invalidateChannelFullBotInfoCache()
	r.invalidateRPCProjectionForUser(botID)
	currentUserID, _, _ := r.currentUserID(ctx)
	u, found, err := r.deps.Users.ByID(ctx, currentUserID, botID)
	if err != nil {
		return nil, internalErr()
	}
	if !found {
		return nil, botInvalidErr()
	}
	if currentUserID == botID {
		return r.tgSelfUser(u), nil
	}
	return r.tgUser(u), nil
}

func (r *Router) botMenuButtonTargetUser(ctx context.Context, botID int64, input tg.InputUserClass) (int64, error) {
	switch v := input.(type) {
	case nil, *tg.InputUserEmpty:
		return 0, nil
	case *tg.InputUserSelf:
		if v == nil {
			return 0, userIDInvalidErr()
		}
		return botID, nil
	case *tg.InputUser:
		if v == nil || v.UserID <= 0 || v.AccessHash == 0 {
			return 0, userIDInvalidErr()
		}
		u, found, err := r.userFromInput(ctx, botID, v)
		if err != nil {
			return 0, internalErr()
		}
		if !found {
			return 0, userIDInvalidErr()
		}
		return u.ID, nil
	default:
		return 0, userIDInvalidErr()
	}
}

func (r *Router) onBotsSetBotMenuButton(ctx context.Context, req *tg.BotsSetBotMenuButtonRequest) (bool, error) {
	botID, err := r.callerBotID(ctx)
	if err != nil {
		return false, err
	}
	button, err := domainBotMenuButton(req.Button)
	if err != nil {
		return false, err
	}
	targetUserID, err := r.botMenuButtonTargetUser(ctx, botID, req.UserID)
	if err != nil {
		return false, err
	}
	if targetUserID == 0 {
		_, err = r.deps.Bots.SetBotMenuButton(ctx, botID, button)
	} else if svc, ok := r.deps.Bots.(botMenuButtonForUserService); ok {
		_, err = svc.SetBotMenuButtonForUser(ctx, botID, targetUserID, button)
	} else {
		err = domain.ErrBotMenuButtonInvalid
	}
	if err != nil {
		return false, setBotMenuButtonErr(err)
	}
	r.invalidateChannelFullBotInfoCache()
	r.invalidateRPCProjectionForUser(botID)
	return true, nil
}

func (r *Router) onBotsGetBotMenuButton(ctx context.Context, userid tg.InputUserClass) (tg.BotMenuButtonClass, error) {
	botID, err := r.callerBotID(ctx)
	if err != nil {
		return nil, err
	}
	targetUserID, err := r.botMenuButtonTargetUser(ctx, botID, userid)
	if err != nil {
		return nil, err
	}
	var button domain.BotMenuButton
	if targetUserID == 0 {
		button, err = r.deps.Bots.GetBotMenuButton(ctx, botID)
	} else if svc, ok := r.deps.Bots.(botMenuButtonForUserService); ok {
		button, err = svc.GetBotMenuButtonForUser(ctx, botID, targetUserID)
	} else {
		err = domain.ErrBotMenuButtonInvalid
	}
	if err != nil {
		return nil, setBotMenuButtonErr(err)
	}
	return tgBotMenuButton(button), nil
}

// --- tg <-> domain conversion ---

func domainBotCommands(in []tg.BotCommand) []domain.BotCommand {
	out := make([]domain.BotCommand, 0, len(in))
	for _, c := range in {
		out = append(out, domain.BotCommand{Command: c.Command, Description: c.Description, Ephemeral: c.Ephemeral})
	}
	return out
}

func tgBotCommands(in []domain.BotCommand) []tg.BotCommand {
	out := make([]tg.BotCommand, 0, len(in))
	for _, c := range in {
		out = append(out, tg.BotCommand{Command: c.Command, Description: c.Description, Ephemeral: c.Ephemeral})
	}
	return out
}

func domainBotMenuButton(in tg.BotMenuButtonClass) (domain.BotMenuButton, error) {
	switch v := in.(type) {
	case *tg.BotMenuButtonDefault:
		return domain.BotMenuButton{Type: domain.BotMenuButtonDefault}, nil
	case *tg.BotMenuButtonCommands:
		return domain.BotMenuButton{Type: domain.BotMenuButtonCommands}, nil
	case *tg.BotMenuButton:
		return domain.BotMenuButton{Type: domain.BotMenuButtonWebView, Text: v.Text, URL: v.URL}, nil
	default:
		return domain.BotMenuButton{}, botMenuButtonInvalidErr()
	}
}

func tgBotMenuButton(b domain.BotMenuButton) tg.BotMenuButtonClass {
	switch b.Type {
	case domain.BotMenuButtonCommands:
		return &tg.BotMenuButtonCommands{}
	case domain.BotMenuButtonWebView:
		return &tg.BotMenuButton{Text: b.Text, URL: b.URL}
	default:
		return &tg.BotMenuButtonDefault{}
	}
}
