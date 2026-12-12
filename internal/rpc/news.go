package rpc

import (
	"context"

	"github.com/iamxvbaba/td/bin"
	"github.com/iamxvbaba/td/tgerr"
	"github.com/iamxvbaba/td/tlprofile"
	"go.uber.org/zap"

	"telesrv/internal/domain"
)

// newsFeedMode resolves the deployment's News feed availability. The unset/zero
// value resolves to disabled (fail closed), as does a non-empty unrecognised value;
// only config.Load maps an unset TELESRV_NEWS_FEED to the enabled default before
// it reaches Deps.NewsFeed, so a Deps built without the field denies feed.*.
func (r *Router) newsFeedMode() domain.NewsFeedMode {
	return domain.ResolveNewsFeedMode(string(r.deps.NewsFeed))
}

// gateNewsFeed enforces the News feed mode at the RPC boundary: disabled answers
// ACCESS_DENIED, premium requires an active Premium subscription. It is applied
// to every feed.* method (through gateFeedHandler) and to the for_news join.
func (r *Router) gateNewsFeed(ctx context.Context) error {
	switch r.newsFeedMode() {
	case domain.NewsFeedDisabled:
		return tgerr.New(403, "ACCESS_DENIED")
	case domain.NewsFeedPremium:
		userID, _, err := r.currentUserID(ctx)
		if err != nil {
			return internalErr()
		}
		premium, err := r.userHasPremium(ctx, userID)
		if err != nil {
			// A users-store failure must not masquerade as a non-premium caller.
			r.log.Warn("news feed premium check failed",
				zap.Int64("user_id", userID), zap.Error(err))
			return internalErr()
		}
		if !premium {
			return premiumAccountRequiredErr()
		}
	}
	return nil
}

// gateFeedHandler registers a feed method behind the News feed gate so the mode
// is enforced uniformly without repeating the check in every handler.
func gateFeedHandler[T bin.Object](r *Router, d *tlprofile.Dispatcher, method tlprofile.SemanticID, handler func(context.Context, T) (any, error)) {
	registerRPC[T](d, method, func(ctx context.Context, req T) (any, error) {
		if err := r.gateNewsFeed(ctx); err != nil {
			return nil, err
		}
		return handler(ctx, req)
	})
}
