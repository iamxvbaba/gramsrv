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
// payments.getResaleStarGiftsMerged is served by
// onPaymentsGetResaleStarGiftsMerged (payments_star_gift_lifecycle.go), and
// messages.reportNotSpam (Layer 235) is served by
// onMessagesReportNotSpam (messages_reports.go).
func (r *Router) registerLayer235(d *tlprofile.Dispatcher) {
	r.registerFeed(d)
	registerRPC[*tg.MessagesReportNotSpamRequest](d, tlprofile.SemanticMethodMessagesReportNotSpam, func(ctx context.Context, req *tg.MessagesReportNotSpamRequest) (any, error) {
		return r.onMessagesReportNotSpam(ctx, req.Peer)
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
