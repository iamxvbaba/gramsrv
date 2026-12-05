package rpc

import (
	"context"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tlprofile"
)

// Layer 236 adds wallet staking and the feed sponsored-messages source.
//
// feed.getSponsoredMessages delegates to the existing sponsored-message
// projection (the empty set, as messages.getSponsoredMessages already answers
// in messages_reports.go). The wallet staking family is served by
// internal/rpc/wallet_staking.go when a staking-pool backend is configured, and
// fails closed with STAKING_UNAVAILABLE otherwise (a configuration state, not
// an unimplemented method).
func (r *Router) registerLayer236(d *tlprofile.Dispatcher) {
	r.registerWalletStaking(d)
	registerRPC[*tg.FeedGetSponsoredMessagesRequest](d, tlprofile.SemanticMethodFeedGetSponsoredMessages, func(ctx context.Context, req *tg.FeedGetSponsoredMessagesRequest) (any, error) {
		return r.onFeedGetSponsoredMessages(ctx, req)
	})
}

// onFeedGetSponsoredMessages (Layer 236) answers the feed sponsored-message
// list. This deployment serves no sponsored feed, so it returns the empty set,
// mirroring messages.getSponsoredMessages.
func (r *Router) onFeedGetSponsoredMessages(ctx context.Context, req *tg.FeedGetSponsoredMessagesRequest) (tg.MessagesSponsoredMessagesClass, error) {
	return &tg.MessagesSponsoredMessagesEmpty{}, nil
}
