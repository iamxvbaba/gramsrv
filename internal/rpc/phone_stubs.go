package rpc

import (
	"context"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tlprofile"
)

// Passive stubs for entry points outside group-call scope (to prevent crashes on tap). Unlisted
// phone.* (the conference family / in-call message family / scheduled / RTMP) go through the router
// fallback: 400/500 NOT_IMPLEMENTED + a compatibility-matrix log, without disconnecting the client.
func (r *Router) registerPhoneStubs(d *tlprofile.Dispatcher) {
	registerRPC[
	// Join-identity candidates: see phone_group_call.go for the real implementation (self + the
	// admin's channel identity).
	*tg.PhoneGetGroupCallJoinAsRequest](d, tlprofile.SemanticMethodPhoneGetGroupCallJoinAs, func(ctx context.
		// Persisting the default join-as preference is still a stub
		// (chatFull.groupcall_default_join_as is not backfilled).
		Context, layerRequest *tg.PhoneGetGroupCallJoinAsRequest) (any, error) {
		return r.onPhoneGetGroupCallJoinAs(ctx, layerRequest.
			Peer)
	})
	registerRPC[*tg.PhoneSaveDefaultGroupCallJoinAsRequest](d, tlprofile.SemanticMethodPhoneSaveDefaultGroupCallJoinAs, func(ctx context.Context, req *tg.PhoneSaveDefaultGroupCallJoinAsRequest) (any, error) {
		return r.onPhoneSaveDefaultGroupCallJoinAs(ctx, req)
	})
	registerRPC[*tg.PhoneToggleGroupCallRecordRequest](d, tlprofile.SemanticMethodPhoneToggleGroupCallRecord, func(ctx context.Context, req *tg.PhoneToggleGroupCallRecordRequest) (any, error) {
		return r.onPhoneToggleGroupCallRecord(ctx, req)
	})
	registerRPC[*tg.PhoneSaveDefaultSendAsRequest](d, tlprofile.SemanticMethodPhoneSaveDefaultSendAs, func(ctx context.Context, req *tg.PhoneSaveDefaultSendAsRequest) (any, error) {
		return r.onPhoneSaveDefaultSendAs(ctx, req)
	})
	registerRPC[*tg.PhoneGetGroupCallStarsRequest](d, tlprofile.SemanticMethodPhoneGetGroupCallStars, func(ctx context.Context, req *tg.PhoneGetGroupCallStarsRequest) (any, error) {
		return r.onPhoneGetGroupCallStars(ctx, req)
	})
	registerRPC[

	// RTMP livestream (Live Stream): see phone_group_call_rtmp.go for the real handler.
	*tg.PhoneGetGroupCallStreamChannelsRequest](d, tlprofile.SemanticMethodPhoneGetGroupCallStreamChannels, func(ctx context.Context, layerRequest *tg.PhoneGetGroupCallStreamChannelsRequest) (any, error) {
		return r.onPhoneGetGroupCallStreamChannels(ctx, layerRequest.
			Call)
	})
	registerRPC[*tg.PhoneGetGroupCallStreamRtmpURLRequest](d, tlprofile.SemanticMethodPhoneGetGroupCallStreamRtmpURL, func(ctx context.Context, layerRequest *tg.PhoneGetGroupCallStreamRtmpURLRequest) (any, error) {
		return r.onPhoneGetGroupCallStreamRtmpURL(ctx, layerRequest)
	})
}
