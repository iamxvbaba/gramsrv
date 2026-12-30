package rpc

import "github.com/iamxvbaba/td/tlprofile"

// Layer 239 adds the agent settings family, the native SIM-status methods, the
// fragment.assignUsername method and payments.getUnlistedStarGifts, and retags
// the transcription, video-display, SIM-status and optional message/store
// projections.
func (r *Router) registerLayer239(d *tlprofile.Dispatcher) {
	r.registerAgent(d)
	r.registerAccountSimBindNative(d)
	r.registerFragmentAssignUsername(d)
	r.registerPaymentsUnlistedStarGifts(d)
}
