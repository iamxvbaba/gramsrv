package rpc

import "github.com/iamxvbaba/td/tlprofile"

// Layer 238 retags updateChannelTooLong and walletStakingInfo while adding only
// optional fields (last_message, daily_profit, monthly_profit, earned_total).
// The layer introduces no new MTProto methods, so it has no method registry of
// its own; the optional field projections are covered by the Layer 238/239
// wire oracles in td and the RPC projection tests.
func (r *Router) registerLayer238(_ *tlprofile.Dispatcher) {}
