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

// PrivacyRulesMutator is an optional PrivacyStore capability that performs a
// read-modify-write on one owner/key under a store-level lock/transaction so
// concurrent instances cannot lose allow-list toggles.
type PrivacyRulesMutator interface {
	MutatePrivacyRules(
		ctx context.Context,
		ownerUserID int64,
		key domain.PrivacyKey,
		mutate func(domain.PrivacyRules) (domain.PrivacyRules, bool, error),
	) (domain.PrivacyRules, bool, error)
}

// NoPaidMessagesTokenStore is an optional PrivacyStore capability used by
// contacts.exportNoPaidMessagesToken / contacts.importNoPaidMessagesToken.
type NoPaidMessagesTokenStore interface {
	// SaveNoPaidMessagesToken persists token; when revokeExisting is true it
	// revokes all previously issued tokens for the owner in the same atomic
	// operation so a revoke=true export can never leave no active token after
	// a partial failure or race.
	SaveNoPaidMessagesToken(ctx context.Context, token domain.NoPaidMessagesToken, revokeExisting bool) error
	GetNoPaidMessagesToken(ctx context.Context, ownerUserID int64, tokenHash [32]byte) (domain.NoPaidMessagesToken, bool, error)
	RevokeNoPaidMessagesTokens(ctx context.Context, ownerUserID int64) error
}
