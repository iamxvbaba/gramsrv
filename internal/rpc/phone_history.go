package rpc

import (
	"context"

	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap"

	"telesrv/internal/domain"
)

const maxPhoneCallHistoryDeleteBatch = 500

// onMessagesDeletePhoneCallHistory removes the caller's stored phone-call
// service messages in bounded batches. With revoke=true the peer's copy of the
// same call messages is removed as well. When more calls remain than one batch,
// Offset is non-zero so official clients repeat the request.
func (r *Router) onMessagesDeletePhoneCallHistory(ctx context.Context, req *tg.MessagesDeletePhoneCallHistoryRequest) (*tg.MessagesAffectedFoundMessages, error) {
	authKeyID, _ := AuthKeyIDFrom(ctx)
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	revoke := false
	if req != nil {
		revoke = req.GetRevoke()
	}
	if r.deps.Messages == nil {
		affected, err := r.affectedMessages(ctx, authKeyID, userID)
		if err != nil {
			return nil, err
		}
		return &tg.MessagesAffectedFoundMessages{Pts: affected.Pts, Messages: []int{}}, nil
	}
	list, err := r.deps.Messages.Search(ctx, userID, domain.MessageFilter{
		PhoneCallsOnly: true,
		Limit:          maxPhoneCallHistoryDeleteBatch,
		NeedTotalCount: true,
	})
	if err != nil {
		return nil, internalErr()
	}
	if len(list.Messages) == 0 {
		affected, err := r.affectedMessages(ctx, authKeyID, userID)
		if err != nil {
			return nil, err
		}
		return &tg.MessagesAffectedFoundMessages{Pts: affected.Pts, Messages: []int{}}, nil
	}
	ids := make([]int, 0, len(list.Messages))
	for _, msg := range list.Messages {
		ids = append(ids, msg.ID)
	}
	sessionID, _ := SessionIDFrom(ctx)
	res, err := r.deps.Messages.DeleteMessages(ctx, userID, domain.DeleteMessagesRequest{
		OwnerUserID:     userID,
		IDs:             ids,
		Revoke:          revoke,
		Date:            int(r.clock.Now().Unix()),
		OriginAuthKeyID: rawAuthKeyIDForOrigin(ctx),
		OriginSessionID: sessionID,
	})
	if err != nil {
		return nil, internalErr()
	}
	self := res.Self()
	pts, ptsCount := self.AffectedPts()
	offset := 0
	if list.Count > len(ids) {
		offset = list.Count - len(ids)
	}
	if pts == 0 {
		affected, err := r.affectedMessages(ctx, authKeyID, userID)
		if err != nil {
			return nil, err
		}
		pts = affected.Pts
	}
	return &tg.MessagesAffectedFoundMessages{
		Pts:      pts,
		PtsCount: ptsCount,
		Offset:   offset,
		Messages: self.MessageIDs,
	}, nil
}

// sendPhoneCallServiceMessage records a terminated call as messageActionPhoneCall history (a full
// replica of the pin service-message pattern, messages_pin.go). Key points:
//   - the sender is always the caller's AdminID — no matter who initiates the discard (official
//     semantics: the caller side renders "outgoing", the callee side renders "missed call/call X
//     minutes", and missed counts as unread on the callee side);
//   - Origin is zeroed: all devices on both sides (including the discard-initiating device) receive
//     updateNewMessage (with pts) via the outbox — the initiating device's RPC response only holds
//     updatePhoneCall, so the service message must come from the update stream; an offline device
//     catches up via getDifference on reconnect, which exactly compensates for the unreliability of
//     direct signaling push (this is where "missed call" comes from);
//   - RandomID is derived deterministically from callID: the state machine guarantees a call records
//     history only once, and an extreme replay is absorbed by the send pipeline's random_id dedup;
//   - failure only Warns and does not roll back: the call state is the truth, history is decoration
//     (the same philosophy as pin).
//
// Note: this path bypasses the RPC layer's checkSendRateLimit (rate limiting sits on the handler
// side) — this is intentional; call-flood protection is carried by the call concurrency cap and the
// ringing timeout.
func (r *Router) sendPhoneCallServiceMessage(ctx context.Context, call domain.PhoneCall) {
	if r.deps.Messages == nil || !call.Terminal() {
		return
	}
	recipientBlocked, err := r.peerBlocksUser(ctx, call.AdminID, call.ParticipantID)
	if err != nil {
		recipientBlocked = false
	}
	_, err = r.deps.Messages.SendPrivateText(ctx, call.AdminID, domain.SendPrivateTextRequest{
		SenderUserID:    call.AdminID,
		RecipientUserID: call.ParticipantID,
		RandomID:        phoneCallServiceMessageRandomID(call.ID),
		Media: &domain.MessageMedia{
			Kind: domain.MessageMediaKindService,
			ServiceAction: &domain.MessageServiceAction{
				Kind: domain.MessageServiceActionPhoneCall,
				Call: &domain.MessagePhoneCallAction{
					CallID:   call.ID,
					Reason:   string(call.DiscardReason),
					Duration: call.Duration,
					Video:    call.Video,
				},
			},
		},
		Date:             int(r.clock.Now().Unix()),
		RecipientBlocked: recipientBlocked,
	})
	if err != nil {
		r.log.Warn("phone call service message",
			zap.Int64("call_id", call.ID),
			zap.Int64("admin_id", call.AdminID),
			zap.Int64("participant_id", call.ParticipantID),
			zap.Error(err))
	}
}

func phoneCallServiceMessageRandomID(callID int64) int64 {
	id := callID ^ 0x70686f6e6563616c // "phonecal"
	if id == 0 {
		return 1
	}
	return id
}
