package store

import (
	"context"

	"telesrv/internal/domain"
)

// PrivacyStore persists account privacy rules by owner user and privacy key.
type PrivacyStore interface {
	GetPrivacyRules(ctx context.Context, ownerUserID int64, key domain.PrivacyKey) (domain.PrivacyRules, bool, error)
	SetPrivacyRules(ctx context.Context, rules domain.PrivacyRules) error
	ListPrivacyRules(ctx context.Context, ownerUserIDs []int64, keys []domain.PrivacyKey) ([]domain.PrivacyRules, error)
}

// NoPaidMessagesTokenStore is an optional PrivacyStore capability used by
// contacts.exportNoPaidMessagesToken / contacts.importNoPaidMessagesToken.
type NoPaidMessagesTokenStore interface {
	SaveNoPaidMessagesToken(ctx context.Context, token domain.NoPaidMessagesToken) error
	GetNoPaidMessagesToken(ctx context.Context, ownerUserID int64, tokenHash [32]byte) (domain.NoPaidMessagesToken, bool, error)
	RevokeNoPaidMessagesTokens(ctx context.Context, ownerUserID int64) error
}
