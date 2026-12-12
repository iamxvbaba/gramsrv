package rpc

import "github.com/iamxvbaba/td/tlprofile"

// Layer 237 adds the feed settings/hidden-channel/translate surface and the
// account SIM-bind family, and retags the feed result constructors to carry the
// required feedSettings field.
//
// The feed additions are served by registerFeedSettings (internal/rpc/feed_settings.go)
// and the SIM-bind family by registerAccountSimBind
// (internal/rpc/account_simbind.go). The retagged feed methods stay registered by
// registerFeed from Layer 235; only their result body changes.
func (r *Router) registerLayer237(d *tlprofile.Dispatcher) {
	r.registerFeedSettings(d)
	r.registerAccountSimBind(d)
}
