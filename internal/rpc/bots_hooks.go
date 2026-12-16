package rpc

import (
	"context"
	"time"

	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap"

	"telesrv/internal/domain"
)

// This file implements the rpc callbacks for app/bots: the session-invalidation loop after a
// token revoke, the online updateBotCommands push after a command change, the updateStickerSets
// online hint after an @Stickers publish, and the transient streaming-draft push for @ChatBot.
// Wired after Router creation via botsService.SetRouterHooks / SetTextDraftPusher (see
// cmd/telesrv/main.go).

// maxBotCommandsPushPeers caps the push fan-out of a single command change (the bot's recent
// dialog peers). Offline/long-tail users beyond it get the new commands on the next getFullUser
// via the bot_info_version bump.
const maxBotCommandsPushPeers = 100

// RevokeBotSessions revokes all of the bot's logged-in sessions: it deletes every authorization
// row and force-disconnects online connections (the same ordering as the
// account.resetAuthorization kick loop).
func (r *Router) RevokeBotSessions(ctx context.Context, botUserID int64) error {
	if r.deps.Auth == nil || botUserID == 0 {
		return nil
	}
	deleted, err := r.deps.Auth.ResetAuthorizations(ctx, botUserID, [8]byte{})
	if err != nil {
		return err
	}
	for _, a := range deleted {
		r.revokeAuthKeySessions(a.AuthKeyID)
		if err := r.clearAuthKeyState(ctx, a.AuthKeyID); err != nil {
			r.log.Warn("revoke bot sessions: clear auth key state",
				zap.Int64("bot_user_id", botUserID), zap.Error(err))
		}
	}
	if len(deleted) > 0 {
		r.log.Info("revoked bot sessions", zap.Int64("bot_user_id", botUserID), zap.Int("count", len(deleted)))
	}
	return nil
}

// PushBotCommandsChanged pushes updateBotCommands to users who have a private-chat dialog with
// the bot and are online (peer = the bot's user peer, matching TDesktop/DrKLO consumption
// semantics). updateBotCommands has no pts/qts and is not part of getDifference -- offline users
// are covered by the bot_info_version bump done alongside the write (re-fetching commands on the
// next getFullUser).
//
// fire-and-forget: runs in its own goroutine (detached from the already-returned setBotCommands
// RPC ctx), otherwise GetDialogs + up to maxBotCommandsPushPeers best-effort pushes would drag
// the RPC response to the sum of congestion timeouts and hold the BotFather stripe lock across
// users. The push is a pure notification, and losses are covered by the version bump, so
// guaranteed delivery is not required. The fan-out is bounded: only the first
// maxBotCommandsPushPeers user peers from the bot's dialog list, then filtered by the online
// snapshot; the over-cap portion falls back to the version bump (a deliberate trade-off).
// InvalidateBotProfileProjection drops the RPC-layer projections embedding
// bot metadata (userFull bot_info and channelFull bot lists). Bot API profile
// and menu-button writes go through app/bots without hitting the MTProto RPC
// handlers, so the service calls this hook directly after committing.
func (r *Router) InvalidateBotProfileProjection(botUserID int64) {
	if r == nil || botUserID == 0 {
		return
	}
	r.invalidateChannelFullBotInfoCache()
	r.invalidateRPCProjectionForUser(botUserID)
}

func (r *Router) PushBotCommandsChanged(ctx context.Context, botUserID int64, commands []domain.BotCommand) {
	if r.deps.Dialogs == nil || r.deps.Sessions == nil || botUserID == 0 {
		return
	}
	r.InvalidateBotProfileProjection(botUserID)
	// Copy the command slice: the caller (service) may reuse the underlying array.
	cmds := append([]domain.BotCommand(nil), commands...)
	go r.pushBotCommandsChanged(context.WithoutCancel(ctx), botUserID, cmds)
}

// PushBotScopedCommandsChanged pushes updateBotCommands for a non-default command scope.
// Global private-chat scopes reuse the private-dialog fan-out; peer scopes target the
// affected user/chat; global group scopes walk the bot's bounded group dialogs. Losses
// remain recoverable via the bot_info_version bump / next command fetch.
func (r *Router) PushBotScopedCommandsChanged(ctx context.Context, botUserID int64, scope domain.BotCommandScope, commands []domain.BotCommand) {
	if r.deps.Sessions == nil || botUserID == 0 {
		return
	}
	normalized, ok := domain.NormalizeBotCommandScope(scope)
	if !ok {
		return
	}
	// updateBotCommands carries no language_code. Pushing a localized bucket
	// would overwrite every online client's currently active locale; those
	// clients re-read their matching bucket via the bumped bot_info_version.
	if normalized.LangCode != "" {
		r.InvalidateBotProfileProjection(botUserID)
		return
	}
	r.InvalidateBotProfileProjection(botUserID)
	cmds := append([]domain.BotCommand(nil), commands...)
	go r.pushBotScopedCommandsChanged(context.WithoutCancel(ctx), botUserID, normalized, cmds)
}

// PushStickerSetsChanged pushes updateStickerSets to a single user's online sessions. This update
// has no pts and is not part of getDifference; the authoritative installed state is already
// written to user_sticker_sets, and offline clients rebuild it on the next
// messages.getAllStickers/messages.getEmojiStickers.
func (r *Router) PushStickerSetsChanged(ctx context.Context, userID int64, kind domain.StickerSetKind) {
	if userID == 0 {
		return
	}
	r.invalidateStickerCatalog(kind)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				r.log.Error("push sticker sets panicked", zap.Int64("user_id", userID), zap.Any("panic", rec))
			}
		}()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		r.pushStickerSetsUpdate(ctx, userID, kind)
	}()
}

// PushBotTextDraft pushes the built-in service bot's streaming text draft. The draft is a
// TDesktop-specific transient typing action, writing no message/dialog/pts/outbox; the ultimately
// recoverable fact is still carried by the ordinary bot message stored afterwards.
func (r *Router) PushBotTextDraft(ctx context.Context, botUserID, userID, randomID int64, text string) {
	if botUserID == 0 || userID == 0 || randomID == 0 || text == "" {
		return
	}
	r.pushUserMessageTransient(context.WithoutCancel(ctx), userID, "push bot text draft", &tg.UpdateShort{
		Update: &tg.UpdateUserTyping{
			UserID: botUserID,
			Action: &tg.SendMessageTextDraftAction{
				RandomID: randomID,
				Text:     tg.TextWithEntities{Text: text},
			},
		},
		Date: int(r.clock.Now().Unix()),
	})
}

func (r *Router) pushBotCommandsChanged(ctx context.Context, botUserID int64, commands []domain.BotCommand) {
	defer func() {
		if rec := recover(); rec != nil {
			r.log.Error("push bot commands panicked", zap.Int64("bot_user_id", botUserID), zap.Any("panic", rec))
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	list, err := r.deps.Dialogs.GetDialogs(ctx, botUserID, domain.DialogFilter{Limit: maxBotCommandsPushPeers})
	if err != nil {
		r.log.Warn("push bot commands: list bot dialogs", zap.Int64("bot_user_id", botUserID), zap.Error(err))
		return
	}
	candidates := make([]int64, 0, len(list.Dialogs))
	for _, dialog := range list.Dialogs {
		if dialog.Peer.Type == domain.PeerTypeUser && dialog.Peer.ID != 0 && dialog.Peer.ID != botUserID {
			candidates = append(candidates, dialog.Peer.ID)
		}
	}
	if len(candidates) == 0 {
		return
	}
	if provider, ok := r.deps.Sessions.(OnlineUserProvider); ok {
		candidates = provider.OnlineUserIDsForCandidates(candidates, maxBotCommandsPushPeers)
	}
	if len(candidates) == 0 {
		return
	}
	update := &tg.Updates{
		Updates: []tg.UpdateClass{&tg.UpdateBotCommands{
			Peer:     &tg.PeerUser{UserID: botUserID},
			BotID:    botUserID,
			Commands: tgBotCommands(commands),
		}},
		Date: int(r.clock.Now().Unix()),
	}
	for _, userID := range candidates {
		r.pushUserMessage(ctx, userID, "push bot commands", update)
	}
}

const maxBotCommandsPushChannels = 20

func (r *Router) pushBotScopedCommandsChanged(ctx context.Context, botUserID int64, scope domain.BotCommandScope, commands []domain.BotCommand) {
	defer func() {
		if rec := recover(); rec != nil {
			r.log.Error("push scoped bot commands panicked", zap.Int64("bot_user_id", botUserID), zap.String("scope", string(scope.Kind)), zap.Any("panic", rec))
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	switch scope.Kind {
	case domain.BotCommandScopeKindUsers:
		r.pushBotCommandsChanged(ctx, botUserID, commands)
	case domain.BotCommandScopeKindDefault:
		// e.g. default scope with a language code still applies to private chats.
		r.pushBotCommandsChanged(ctx, botUserID, commands)
	case domain.BotCommandScopeKindChats, domain.BotCommandScopeKindChatAdmins:
		if r.deps.Dialogs == nil {
			return
		}
		list, err := r.deps.Dialogs.GetDialogs(ctx, botUserID, domain.DialogFilter{Limit: maxBotCommandsPushChannels})
		if err != nil {
			r.log.Warn("push scoped bot commands: list bot dialogs", zap.Int64("bot_user_id", botUserID), zap.Error(err))
			return
		}
		for _, dialog := range list.Dialogs {
			if dialog.Peer.Type != domain.PeerTypeChannel || dialog.Peer.ID == 0 {
				continue
			}
			r.pushChannelBotCommands(ctx, botUserID, dialog.Peer.ID, scope.Kind == domain.BotCommandScopeKindChatAdmins, 0, commands)
		}
	case domain.BotCommandScopeKindPeer, domain.BotCommandScopeKindPeerAdmins:
		switch scope.Peer.Type {
		case domain.PeerTypeUser:
			if scope.Peer.ID != 0 && scope.Peer.ID != botUserID {
				r.pushUserBotCommands(ctx, scope.Peer.ID, botUserID, commands)
			}
		case domain.PeerTypeChannel:
			r.pushChannelBotCommands(ctx, botUserID, scope.Peer.ID, scope.Kind == domain.BotCommandScopeKindPeerAdmins, 0, commands)
		}
	case domain.BotCommandScopeKindPeerUser:
		switch scope.Peer.Type {
		case domain.PeerTypeUser:
			if scope.UserID != 0 && scope.UserID != botUserID {
				r.pushUserBotCommands(ctx, scope.UserID, botUserID, commands)
			}
		case domain.PeerTypeChannel:
			if scope.UserID != 0 {
				r.pushChannelBotCommands(ctx, botUserID, scope.Peer.ID, false, scope.UserID, commands)
			}
		}
	}
}

func (r *Router) pushUserBotCommands(ctx context.Context, userID, botUserID int64, commands []domain.BotCommand) {
	if userID == 0 || userID == botUserID {
		return
	}
	update := &tg.Updates{
		Updates: []tg.UpdateClass{&tg.UpdateBotCommands{
			Peer:     &tg.PeerUser{UserID: botUserID},
			BotID:    botUserID,
			Commands: tgBotCommands(commands),
		}},
		Date: int(r.clock.Now().Unix()),
	}
	r.pushUserMessage(ctx, userID, "push scoped bot commands", update)
}

func (r *Router) pushChannelBotCommands(ctx context.Context, botUserID, channelID int64, adminsOnly bool, onlyUserID int64, commands []domain.BotCommand) {
	if channelID <= 0 {
		return
	}
	recipients := []int64{}
	if onlyUserID > 0 {
		recipients = []int64{onlyUserID}
	} else if r.deps.Channels != nil {
		filter := domain.ChannelParticipantsFilter{Kind: domain.ChannelParticipantsRecent}
		if adminsOnly {
			filter.Kind = domain.ChannelParticipantsAdmins
		}
		list, err := r.deps.Channels.GetParticipants(ctx, botUserID, channelID, filter, 0, maxBotCommandsPushPeers)
		if err != nil {
			r.log.Debug("push scoped bot commands: list channel participants",
				zap.Int64("bot_user_id", botUserID), zap.Int64("channel_id", channelID), zap.Error(err))
			return
		}
		for _, member := range list.Participants {
			if member.UserID != 0 {
				recipients = append(recipients, member.UserID)
			}
		}
	}
	if len(recipients) == 0 {
		return
	}
	if provider, ok := r.deps.Sessions.(OnlineUserProvider); ok {
		recipients = provider.OnlineUserIDsForCandidates(recipients, maxBotCommandsPushPeers)
	}
	if len(recipients) == 0 {
		return
	}
	update := &tg.Updates{
		Updates: []tg.UpdateClass{&tg.UpdateBotCommands{
			Peer:     &tg.PeerChannel{ChannelID: channelID},
			BotID:    botUserID,
			Commands: tgBotCommands(commands),
		}},
		Date: int(r.clock.Now().Unix()),
	}
	for _, userID := range recipients {
		r.pushUserMessage(ctx, userID, "push scoped bot commands", update)
	}
}
