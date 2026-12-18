package rpc

import (
	"context"

	"go.uber.org/zap"

	"telesrv/internal/domain"
)

// userLanguageObserver is the optional UsersService capability that persists
// normalized client language for aggregate channel statistics.
type userLanguageObserver interface {
	ObserveUserLanguage(ctx context.Context, userID int64, languageCode string) error
}

const maxObservedUserLanguages = 16384

// observeUserLanguage records the normalized primary client language of the
// authenticated user when initConnection/auth-key metadata is present. It is
// best-effort telemetry: failures are logged at debug level and the RPC
// proceeds, and a per-user cache suppresses repeated writes to the same value.
func (r *Router) observeUserLanguage(ctx context.Context, userID int64, info ClientInfo) {
	if userID == 0 || r.deps.Users == nil {
		return
	}
	language := domain.NormalizeUserLanguage(domain.ClientSessionMetadata{
		LangCode:       info.LangCode,
		SystemLangCode: info.SystemLangCode,
	}.PreferredLanguage())
	if language == "" {
		return
	}
	observer, ok := r.deps.Users.(userLanguageObserver)
	if !ok {
		return
	}
	r.observedUserLanguagesMu.Lock()
	if r.observedUserLanguages == nil {
		r.observedUserLanguages = make(map[int64]string)
	}
	if r.observedUserLanguages[userID] == language {
		r.observedUserLanguagesMu.Unlock()
		return
	}
	if len(r.observedUserLanguages) >= maxObservedUserLanguages {
		if _, exists := r.observedUserLanguages[userID]; !exists {
			clear(r.observedUserLanguages)
		}
	}
	previous, hadPrevious := r.observedUserLanguages[userID]
	r.observedUserLanguages[userID] = language
	r.observedUserLanguagesMu.Unlock()

	if err := observer.ObserveUserLanguage(ctx, userID, language); err != nil {
		r.observedUserLanguagesMu.Lock()
		if r.observedUserLanguages[userID] == language {
			if hadPrevious {
				r.observedUserLanguages[userID] = previous
			} else {
				delete(r.observedUserLanguages, userID)
			}
		}
		r.observedUserLanguagesMu.Unlock()
		if r.log != nil {
			r.log.Debug("observe user language failed",
				zap.Int64("user_id", userID),
				zap.String("language", language),
				zap.Error(err),
			)
		}
	}
}
