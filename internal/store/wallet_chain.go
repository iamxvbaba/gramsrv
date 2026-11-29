package store

import (
	"context"

	"telesrv/internal/domain"
)

// WalletChainTransactionStore persists the wallet movements telesrv can resolve
// by the identifiers the client holds (random_id, message hash).
type WalletChainTransactionStore interface {
	// RecordWalletChainTransaction stores one movement. Recording the same
	// (user, random_id) twice is idempotent.
	RecordWalletChainTransaction(ctx context.Context, tx domain.WalletChainTransaction) error
	// WalletChainTransactionsByIDs resolves movements by their client-facing ID
	// (the decimal random_id).
	WalletChainTransactionsByIDs(ctx context.Context, userID int64, ids []string) ([]domain.WalletChainTransaction, error)
	// WalletChainTransactionsByMsgHash resolves movements by message hash.
	WalletChainTransactionsByMsgHash(ctx context.Context, userID int64, hashes []string) ([]domain.WalletChainTransaction, error)
}
