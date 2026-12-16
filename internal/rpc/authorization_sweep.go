package rpc

import (
	"context"
	"time"

	"go.uber.org/zap"
)

// RunAuthorizationExpirySweeper periodically revalidates active session
// authorizations so an idle connection whose authorization TTL elapsed is
// revoked and closed even when it sends no further RPCs (and therefore would
// not hit the inbound auth cache check).
func (r *Router) RunAuthorizationExpirySweeper(ctx context.Context, interval time.Duration) {
	if r == nil {
		return
	}
	if interval <= 0 {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		r.SweepExpiredAuthorizations(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// SweepExpiredAuthorizations checks every active business authorization and
// tears down connections whose durable authorization is gone or expired.
func (r *Router) SweepExpiredAuthorizations(ctx context.Context) {
	if r == nil || r.deps.Auth == nil || r.deps.Sessions == nil {
		return
	}
	provider, ok := r.deps.Sessions.(ActiveBusinessAuthorizationProvider)
	if !ok {
		return
	}
	for authKeyID, activeUserID := range provider.ActiveBusinessAuthorizations() {
		if authKeyID == ([8]byte{}) {
			continue
		}
		_, found, err := r.lookupAuthUser(ctx, authKeyID)
		if err != nil {
			if r.log != nil {
				r.log.Debug("authorization expiry sweep lookup failed", zap.Error(err))
			}
			continue
		}
		if found || activeUserID == 0 {
			continue
		}
		r.expireAuthorizationSession(ctx, authKeyID, activeUserID)
	}
}
