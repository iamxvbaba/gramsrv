package rpc

import (
	"context"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tlprofile"
)

// Layer 235 adds the feed subsystem, bot profile widgets and bot settings,
// merged star-gift resale, VOIP models, channel news, and the spam/report
// additions.
//
// messages.getVoipModels is answered here (the bounded empty vector, like
// messages.getTranscriptionModels in widgets.go) and the feed subsystem is
// registered by registerFeed (internal/rpc/feed.go). The rest of the surface is
// not implemented yet: every method is still registered so a Layer 235 client
// gets a scoped NOT_IMPLEMENTED error instead of the unhandled-RPC
// compatibility trace. The remaining feature work replaces these stubs in place
// (wallet_staking.go, and the widget/bot stores).
func (r *Router) registerLayer235(d *tlprofile.Dispatcher) {
	r.registerFeed(d)
	registerRPC[*tg.MessagesReportNotSpamRequest](d, tlprofile.SemanticMethodMessagesReportNotSpam, func(context.Context, *tg.MessagesReportNotSpamRequest) (any, error) {
		return nil, notImplementedErr()
	})
	registerRPC[*tg.MessagesGetVoipModelsRequest](d, tlprofile.SemanticMethodMessagesGetVoipModels, func(ctx context.Context, req *tg.MessagesGetVoipModelsRequest) (any, error) {
		return r.onMessagesGetVoipModels(ctx, req)
	})
	registerRPC[*tg.BotsSetBotSettingsRequest](d, tlprofile.SemanticMethodBotsSetBotSettings, func(context.Context, *tg.BotsSetBotSettingsRequest) (any, error) {
		return nil, notImplementedErr()
	})
	registerRPC[*tg.BotsGetProfileWidgetQueryAnswerRequest](d, tlprofile.SemanticMethodBotsGetProfileWidgetQueryAnswer, func(context.Context, *tg.BotsGetProfileWidgetQueryAnswerRequest) (any, error) {
		return nil, notImplementedErr()
	})
	registerRPC[*tg.BotsEditProfileWidgetDataRequest](d, tlprofile.SemanticMethodBotsEditProfileWidgetData, func(context.Context, *tg.BotsEditProfileWidgetDataRequest) (any, error) {
		return nil, notImplementedErr()
	})
	registerRPC[*tg.BotsEditProfileWidgetChatDataRequest](d, tlprofile.SemanticMethodBotsEditProfileWidgetChatData, func(context.Context, *tg.BotsEditProfileWidgetChatDataRequest) (any, error) {
		return nil, notImplementedErr()
	})
	registerRPC[*tg.BotsGetProfileWidgetPublicDataRequest](d, tlprofile.SemanticMethodBotsGetProfileWidgetPublicData, func(context.Context, *tg.BotsGetProfileWidgetPublicDataRequest) (any, error) {
		return nil, notImplementedErr()
	})
	registerRPC[*tg.PaymentsGetResaleStarGiftsMergedRequest](d, tlprofile.SemanticMethodPaymentsGetResaleStarGiftsMerged, func(context.Context, *tg.PaymentsGetResaleStarGiftsMergedRequest) (any, error) {
		return nil, notImplementedErr()
	})
}

// onMessagesGetVoipModels (Layer 235) advertises the VOIP model list. This
// deployment ships no VOIP model documents, so it answers the bounded empty
// vector, exactly like messages.getTranscriptionModels in widgets.go.
func (r *Router) onMessagesGetVoipModels(ctx context.Context, req *tg.MessagesGetVoipModelsRequest) ([]tg.VoipModel, error) {
	return []tg.VoipModel{}, nil
}
