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
// in messages_reports.go). The wallet staking family is not implemented yet —
// this deployment has no staking contract — but is registered so a Layer 236
// client gets a scoped NOT_IMPLEMENTED error instead of the unhandled-RPC
// compatibility trace; internal/rpc/wallet_staking.go replaces those stubs.
func (r *Router) registerLayer236(d *tlprofile.Dispatcher) {
	registerRPC[*tg.WalletGetStakingInfoRequest](d, tlprofile.SemanticMethodWalletGetStakingInfo, func(context.Context, *tg.WalletGetStakingInfoRequest) (any, error) {
		return nil, notImplementedErr()
	})
	registerRPC[*tg.WalletStakeRequest](d, tlprofile.SemanticMethodWalletStake, func(context.Context, *tg.WalletStakeRequest) (any, error) {
		return nil, notImplementedErr()
	})
	registerRPC[*tg.WalletUnstakeRequest](d, tlprofile.SemanticMethodWalletUnstake, func(context.Context, *tg.WalletUnstakeRequest) (any, error) {
		return nil, notImplementedErr()
	})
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
