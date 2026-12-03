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
// messages.getTranscriptionModels in widgets.go), the feed subsystem is
// registered by registerFeed (internal/rpc/feed.go), bots.setBotSettings plus
// the bot profile-widget family are registered here/in bot_profile_widgets.go,
// and payments.getResaleStarGiftsMerged is served by
// onPaymentsGetResaleStarGiftsMerged (payments_star_gift_lifecycle.go).
// messages.reportNotSpam remains a registered fail-closed stub so a Layer 235
// client gets a scoped NOT_IMPLEMENTED error instead of the unhandled-RPC
// compatibility trace.
func (r *Router) registerLayer235(d *tlprofile.Dispatcher) {
	r.registerFeed(d)
	registerRPC[*tg.MessagesReportNotSpamRequest](d, tlprofile.SemanticMethodMessagesReportNotSpam, func(context.Context, *tg.MessagesReportNotSpamRequest) (any, error) {
		return nil, notImplementedErr()
	})
	registerRPC[*tg.MessagesGetVoipModelsRequest](d, tlprofile.SemanticMethodMessagesGetVoipModels, func(ctx context.Context, req *tg.MessagesGetVoipModelsRequest) (any, error) {
		return r.onMessagesGetVoipModels(ctx, req)
	})
	registerRPC[*tg.BotsSetBotSettingsRequest](d, tlprofile.SemanticMethodBotsSetBotSettings, func(ctx context.Context, req *tg.BotsSetBotSettingsRequest) (any, error) {
		return r.onBotsSetBotSettings(ctx, req)
	})
	r.registerBotProfileWidgets(d)
	registerRPC[*tg.PaymentsGetResaleStarGiftsMergedRequest](d, tlprofile.SemanticMethodPaymentsGetResaleStarGiftsMerged, func(ctx context.Context, req *tg.PaymentsGetResaleStarGiftsMergedRequest) (any, error) {
		return r.onPaymentsGetResaleStarGiftsMerged(ctx, req)
	})
}

// onMessagesGetVoipModels (Layer 235) advertises the VOIP model list. This
// deployment ships no VOIP model documents, so it answers the bounded empty
// vector, exactly like messages.getTranscriptionModels in widgets.go.
func (r *Router) onMessagesGetVoipModels(ctx context.Context, req *tg.MessagesGetVoipModelsRequest) ([]tg.VoipModel, error) {
	return []tg.VoipModel{}, nil
}
