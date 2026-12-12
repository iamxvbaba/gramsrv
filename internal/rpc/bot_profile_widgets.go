package rpc

import (
	"context"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tlprofile"
	"go.uber.org/zap"

	"telesrv/internal/domain"
)

// Layer 235 bot profile widgets. A bot owns a single profile widget
// (botProfileWidget) that is projected into userFull.bot_profile_widget, can be
// queried by a viewer (bots.getProfileWidgetQueryAnswer + the shared
// messages.setBotWidgetQueryAnswer answer path), and carries shared public data
// (bots.editProfileWidgetData) plus per-viewer chat data
// (bots.editProfileWidgetChatData). The query-answer registry is the same
// process/shared answerRegistry used by the Layer 233 message widgets.

// registerBotProfileWidgets registers the Layer 235 profile-widget family. It
// is called from registerLayer235, replacing the previous fail-closed stubs.
func (r *Router) registerBotProfileWidgets(d *tlprofile.Dispatcher) {
	registerRPC[*tg.BotsEditProfileWidgetDataRequest](d, tlprofile.SemanticMethodBotsEditProfileWidgetData, func(ctx context.Context, req *tg.BotsEditProfileWidgetDataRequest) (any, error) {
		return r.onBotsEditProfileWidgetData(ctx, req)
	})
	registerRPC[*tg.BotsEditProfileWidgetChatDataRequest](d, tlprofile.SemanticMethodBotsEditProfileWidgetChatData, func(ctx context.Context, req *tg.BotsEditProfileWidgetChatDataRequest) (any, error) {
		return r.onBotsEditProfileWidgetChatData(ctx, req)
	})
	registerRPC[*tg.BotsGetProfileWidgetPublicDataRequest](d, tlprofile.SemanticMethodBotsGetProfileWidgetPublicData, func(ctx context.Context, req *tg.BotsGetProfileWidgetPublicDataRequest) (any, error) {
		return r.onBotsGetProfileWidgetPublicData(ctx, req)
	})
	registerRPC[*tg.BotsGetProfileWidgetQueryAnswerRequest](d, tlprofile.SemanticMethodBotsGetProfileWidgetQueryAnswer, func(ctx context.Context, req *tg.BotsGetProfileWidgetQueryAnswerRequest) (any, error) {
		return r.onBotsGetProfileWidgetQueryAnswer(ctx, req)
	})
}

// resolveProfileWidgetBot resolves a bot:InputUser to the target bot account.
func (r *Router) resolveProfileWidgetBot(ctx context.Context, callerID int64, in tg.InputUserClass) (domain.User, bool, error) {
	if in == nil || r.deps.Users == nil {
		return domain.User{}, false, nil
	}
	u, found, err := r.userFromInput(ctx, callerID, in)
	if err != nil || !found {
		return domain.User{}, false, err
	}
	if !u.Bot {
		return domain.User{}, false, nil
	}
	return u, true, nil
}

func (r *Router) onBotsEditProfileWidgetData(ctx context.Context, req *tg.BotsEditProfileWidgetDataRequest) (bool, error) {
	if req == nil {
		return false, dataInvalidErr()
	}
	botID, err := r.callerBotID(ctx)
	if err != nil {
		return false, err
	}
	if len(req.PublicData) > maxWidgetDataBytes {
		return false, dataInvalidErr()
	}
	if r.deps.Widgets == nil {
		return false, notImplementedErr()
	}
	widget, found, err := r.deps.Widgets.GetProfileWidget(ctx, botID)
	if err != nil {
		return false, internalErr()
	}
	if !found {
		// A profile widget is queryable by default; the bot only ever edits the
		// public data, so the first edit materialises the widget.
		widget = domain.BotProfileWidget{BotUserID: botID, CanQuery: true}
	}
	cacheTime := widget.CacheTime
	if ct, ok := req.GetCacheTime(); ok {
		cacheTime = ct
	}
	widget.PublicData = req.PublicData
	widget.PublicDataHash = domain.WidgetDataHash(req.PublicData)
	widget.CacheTime = cacheTime
	if err := r.deps.Widgets.UpsertProfileWidget(ctx, widget); err != nil {
		return false, internalErr()
	}
	r.invalidateRPCProjectionForUser(botID)
	r.pushProfileWidgetUpdate(ctx, botID)
	return true, nil
}

func (r *Router) onBotsEditProfileWidgetChatData(ctx context.Context, req *tg.BotsEditProfileWidgetChatDataRequest) (bool, error) {
	if req == nil || req.UserID == nil {
		return false, dataInvalidErr()
	}
	botID, err := r.callerBotID(ctx)
	if err != nil {
		return false, err
	}
	if len(req.ChatData) > maxWidgetDataBytes {
		return false, dataInvalidErr()
	}
	if r.deps.Widgets == nil {
		return false, notImplementedErr()
	}
	// The chat_data is keyed by the peer it is shown to; only a resolvable user
	// peer is accepted (a bot cannot attach profile chat data to a channel). The
	// caller must present the peer's real access hash (the bot learns it when the
	// user contacts it): an AccessHash of 0 would otherwise let a bot write chat
	// data for, and push an update to, any guessed user id.
	raw, ok := req.UserID.(*tg.InputUser)
	if !ok || raw.AccessHash == 0 {
		return false, peerIDInvalidErr()
	}
	viewer, found, err := r.userFromInput(ctx, botID, req.UserID)
	if err != nil {
		return false, internalErr()
	}
	if !found || viewer.Bot {
		return false, peerIDInvalidErr()
	}
	if err := r.deps.Widgets.UpsertProfileWidgetChatData(ctx, botID, viewer.ID, req.ChatData); err != nil {
		return false, internalErr()
	}
	r.invalidateRPCProjectionForPair(viewer.ID, botID)
	r.pushUserMessage(ctx, viewer.ID, "push bot profile widget chat data", &tg.Updates{
		Updates: []tg.UpdateClass{&tg.UpdateBotProfileWidgetData{BotID: botID, ChatData: req.ChatData}},
		Date:    int(r.clock.Now().Unix()),
	})
	return true, nil
}

func (r *Router) onBotsGetProfileWidgetPublicData(ctx context.Context, req *tg.BotsGetProfileWidgetPublicDataRequest) (tg.MessagesWidgetPublicDataClass, error) {
	if req == nil {
		return nil, dataInvalidErr()
	}
	currentUserID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	bot, found, err := r.resolveProfileWidgetBot(ctx, currentUserID, req.Bot)
	if err != nil {
		return nil, internalErr()
	}
	if !found {
		return nil, botInvalidErr()
	}
	if r.deps.Widgets == nil {
		return &tg.MessagesWidgetPublicData{}, nil
	}
	widget, found, err := r.deps.Widgets.GetProfileWidget(ctx, bot.ID)
	if err != nil {
		return nil, internalErr()
	}
	if !found {
		return &tg.MessagesWidgetPublicData{}, nil
	}
	if req.Hash != 0 && req.Hash == widget.PublicDataHash {
		return &tg.MessagesWidgetPublicDataNotModified{Period: widget.CacheTime}, nil
	}
	return &tg.MessagesWidgetPublicData{
		Hash: widget.PublicDataHash, Data: widget.PublicData, Period: widget.CacheTime,
	}, nil
}

func (r *Router) onBotsGetProfileWidgetQueryAnswer(ctx context.Context, req *tg.BotsGetProfileWidgetQueryAnswerRequest) (*tg.MessagesBotWidgetQueryAnswer, error) {
	if req == nil || req.QueryType == nil {
		return nil, dataInvalidErr()
	}
	if len(req.Data) > domain.MaxCallbackDataLen {
		return nil, dataInvalidErr()
	}
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	bot, found, err := r.resolveProfileWidgetBot(ctx, userID, req.Bot)
	if err != nil {
		return nil, internalErr()
	}
	if !found {
		return nil, botInvalidErr()
	}
	if r.deps.Widgets == nil {
		return nil, dataInvalidErr()
	}
	widget, found, err := r.deps.Widgets.GetProfileWidget(ctx, bot.ID)
	if err != nil {
		return nil, internalErr()
	}
	if !found || !widget.CanQuery {
		return nil, dataInvalidErr()
	}
	queryID, pending, err := r.widgets.registerContext(ctx, r.clock.Now(), bot.ID, userID, widgetQueryTimeout)
	if err != nil {
		r.log.Warn("register bot profile widget query", zap.Error(err))
		return nil, internalErr()
	}
	defer r.widgets.deregisterContext(context.Background(), bot.ID, queryID)

	update := &tg.UpdateBotProfileWidgetQuery{
		QueryID: queryID, QueryType: req.QueryType, UserID: userID,
		Data: append([]byte(nil), req.Data...),
	}
	if widgetQueryWantsWallet(req.QueryType) {
		if card, ok := r.walletCardForUser(ctx, userID); ok {
			update.SetWalletCard(card)
		}
	}
	r.pushUserMessage(ctx, bot.ID, "push bot profile widget query", &tg.Updates{
		Updates: []tg.UpdateClass{update},
		Date:    int(r.clock.Now().Unix()),
	})
	return r.waitBotWidgetQueryAnswer(ctx, bot.ID, queryID, pending)
}

// pushProfileWidgetUpdate emits updateBotProfileWidget to the bot account's own
// sessions after a public-data edit. The viewer set of a profile widget cannot
// be enumerated, so the update is a best-effort hint; a viewer that misses it
// re-fetches userFull (the edit also invalidated the projection cache).
func (r *Router) pushProfileWidgetUpdate(ctx context.Context, botID int64) {
	widget, found, err := r.deps.Widgets.GetProfileWidget(ctx, botID)
	if err != nil || !found {
		return
	}
	tlWidget := botProfileWidgetToTL(widget)
	if tlWidget == nil {
		return
	}
	update := &tg.UpdateBotProfileWidget{BotID: botID}
	update.SetWidget(*tlWidget)
	r.pushUserMessage(ctx, botID, "push bot profile widget", &tg.Updates{
		Updates: []tg.UpdateClass{update},
		Date:    int(r.clock.Now().Unix()),
	})
}

// botProfileWidgetToTL projects the stored profile widget. chat_data is
// viewer-scoped and therefore never included in the broadcast update.
func botProfileWidgetToTL(widget domain.BotProfileWidget) *tg.BotProfileWidget {
	if widget.BotUserID == 0 {
		return nil
	}
	out := &tg.BotProfileWidget{Payload: append([]byte(nil), widget.Payload...)}
	out.SetCanQuery(widget.CanQuery)
	out.SetBackgroundQuery(widget.BackgroundQuery)
	out.SetPublicData(widget.PublicData)
	out.SetPublicDataHash(widget.PublicDataHash)
	return out
}

// profileWidgetForViewer builds the userFull.bot_profile_widget for a viewer,
// including that viewer's per-viewer chat_data. It returns ok=false when the bot
// has no profile widget.
func (r *Router) profileWidgetForViewer(ctx context.Context, viewerUserID, botID int64) (tg.BotProfileWidget, bool) {
	if r.deps.Widgets == nil {
		return tg.BotProfileWidget{}, false
	}
	widget, found, err := r.deps.Widgets.GetProfileWidget(ctx, botID)
	if err != nil || !found {
		return tg.BotProfileWidget{}, false
	}
	out := tg.BotProfileWidget{Payload: append([]byte(nil), widget.Payload...)}
	out.SetCanQuery(widget.CanQuery)
	out.SetBackgroundQuery(widget.BackgroundQuery)
	out.SetPublicData(widget.PublicData)
	out.SetPublicDataHash(widget.PublicDataHash)
	if viewerUserID != 0 && viewerUserID != botID {
		if chatData, found, err := r.deps.Widgets.GetProfileWidgetChatData(ctx, botID, viewerUserID); err == nil && found && chatData != "" {
			out.SetChatData(chatData)
		}
	}
	return out, true
}

// invalidateRPCProjectionForPair clears a single (viewer, target) projection
// entry so a chat_data edit is visible immediately.
func (r *Router) invalidateRPCProjectionForPair(viewerUserID, targetUserID int64) {
	if r.userFullProjectionCache != nil {
		r.userFullProjectionCache.DeletePair(viewerUserID, targetUserID)
	}
}
