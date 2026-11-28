package rpc

import (
	"context"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tlprofile"
)

// Layer 234 adds the onchain collectible-gift family, AI chat styles,
// transcription models and messages.inviteUsersToBot.
//
// The onchain methods live in payments_star_gift_onchain.go, AI chat styles in
// aicompose.go and transcription models in widgets.go. messages.inviteUsersToBot
// is the one addition still without a local implementation: its semantics
// (inviting users into a bot's forum) need the monoforum surface, so it is
// registered explicitly and fails closed with NOT_IMPLEMENTED instead of
// reaching the unhandled-RPC compatibility trace.
func (r *Router) registerLayer234(d *tlprofile.Dispatcher) {
	registerRPC[*tg.MessagesInviteUsersToBotRequest](d, tlprofile.SemanticMethodMessagesInviteUsersToBot, func(context.Context, *tg.MessagesInviteUsersToBotRequest) (any, error) {
		return nil, notImplementedErr()
	})
}
