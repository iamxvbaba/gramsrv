package memory

import (
	"context"
	"strconv"
	"sync"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// WalletChainTransactionStore is the in-memory store.WalletChainTransactionStore.
type WalletChainTransactionStore struct {
	mu      sync.Mutex
	records []domain.WalletChainTransaction
	index   map[[2]int64]int // (userID, randomID) -> position
}

var _ store.WalletChainTransactionStore = (*WalletChainTransactionStore)(nil)

func NewWalletChainTransactionStore() *WalletChainTransactionStore {
	return &WalletChainTransactionStore{index: map[[2]int64]int{}}
}

func (s *WalletChainTransactionStore) RecordWalletChainTransaction(_ context.Context, tx domain.WalletChainTransaction) error {
	if tx.UserID <= 0 {
		return domain.ErrWalletProofInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := [2]int64{tx.UserID, tx.RandomID}
	if tx.RandomID != 0 {
		if pos, ok := s.index[key]; ok {
			s.records[pos] = tx
			return nil
		}
	}
	s.records = append(s.records, tx)
	if tx.RandomID != 0 {
		s.index[key] = len(s.records) - 1
	}
	return nil
}

func (s *WalletChainTransactionStore) WalletChainTransactionsByIDs(_ context.Context, userID int64, ids []string) ([]domain.WalletChainTransaction, error) {
	if userID <= 0 || len(ids) == 0 {
		return nil, nil
	}
	want := map[int64]bool{}
	for _, id := range ids {
		if n, err := strconv.ParseInt(id, 10, 64); err == nil {
			want[n] = true
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]domain.WalletChainTransaction, 0, len(want))
	for _, tx := range s.records {
		if tx.UserID == userID && want[tx.RandomID] {
			out = append(out, tx)
		}
	}
	return out, nil
}

func (s *WalletChainTransactionStore) WalletChainTransactionsByMsgHash(_ context.Context, userID int64, hashes []string) ([]domain.WalletChainTransaction, error) {
	if userID <= 0 || len(hashes) == 0 {
		return nil, nil
	}
	want := map[string]bool{}
	for _, h := range hashes {
		want[h] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]domain.WalletChainTransaction, 0, len(want))
	for _, tx := range s.records {
		if tx.UserID == userID && tx.MsgHash != "" && want[tx.MsgHash] {
			out = append(out, tx)
		}
	}
	return out, nil
}
