package rpc

import (
	"context"

	"github.com/iamxvbaba/td/proto"
	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap"

	"telesrv/internal/domain"
)

// currentAuthorizationSettings returns the persisted settings of the current
// connection's device authorization when available. A missing auth service or
// pre-login context leaves both flags false (allow), preserving lightweight
// test fixtures. Once an auth service is present, lookup errors or a missing
// row fail closed so a transient store error cannot bypass privacy gates.
func (r *Router) currentAuthorizationSettings(ctx context.Context) (encryptedRequestsDisabled, callRequestsDisabled bool) {
	authKeyID, ok := AuthKeyIDFrom(ctx)
	if !ok || authKeyID == ([8]byte{}) || r.deps.Auth == nil {
		return false, false
	}
	a, found, err := r.deps.Auth.Authorization(ctx, authKeyID)
	if err != nil || !found {
		return true, true
	}
	return a.EncryptedRequestsDisabled, a.CallRequestsDisabled
}

// pushUserMessageForAuthorizations pushes an account notification only to the
// target user's authorizations accepted by allow. When the auth service is
// unavailable, no authorization is filtered out, or the session binder cannot
// target individual auth keys, it falls back to the ordinary account push only
// when nothing was filtered; a fully filtered target receives nothing.
func (r *Router) pushUserMessageForAuthorizations(
	ctx context.Context,
	userID int64,
	logMessage string,
	msg tg.UpdatesClass,
	allow func(domain.Authorization) bool,
) int {
	if r.deps.Sessions == nil || userID == 0 || msg == nil {
		return 0
	}
	if r.deps.Auth == nil || allow == nil {
		return r.pushUserMessage(ctx, userID, logMessage, msg)
	}
	items, err := r.deps.Auth.ListAuthorizations(ctx, userID)
	if err != nil || len(items) == 0 {
		// A lookup failure or an account with no live authorizations must not
		// widen a filtered notification to every online session.
		return 0
	}
	allowed := make([]domain.Authorization, 0, len(items))
	for _, a := range items {
		if allow(a) {
			allowed = append(allowed, a)
		}
	}
	if len(allowed) == len(items) {
		return r.pushUserMessage(ctx, userID, logMessage, msg)
	}
	if len(allowed) == 0 {
		return 0
	}
	targeted, ok := r.deps.Sessions.(AuthKeyTargetedSessionBinder)
	if !ok {
		return 0
	}
	sent := 0
	for _, a := range allowed {
		count, pushErr := targeted.PushToUserAuthKey(ctx, userID, a.AuthKeyID, proto.MessageFromServer, msg)
		if pushErr != nil {
			r.log.Debug(logMessage, zap.Int64("user_id", userID), zap.Error(pushErr))
			continue
		}
		sent += count
	}
	return sent
}
