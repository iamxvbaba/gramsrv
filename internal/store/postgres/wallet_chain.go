package postgres

import (
	"context"
	"fmt"
	"strconv"

	"telesrv/internal/domain"
	"telesrv/internal/store"
	"telesrv/internal/store/postgres/sqlcgen"
)

// WalletChainTransactionStore implements store.WalletChainTransactionStore.
type WalletChainTransactionStore struct {
	db sqlcgen.DBTX
}

var _ store.WalletChainTransactionStore = (*WalletChainTransactionStore)(nil)

func NewWalletChainTransactionStore(db sqlcgen.DBTX) *WalletChainTransactionStore {
	return &WalletChainTransactionStore{db: db}
}

const walletChainTransactionColumns = `id,user_id,random_id,msg_hash,peer_user_id,peer_address,comment,amount_nanoton,incoming,date,staking_action`

type walletChainScanner interface {
	Scan(dest ...any) error
}

func scanWalletChainTransaction(row walletChainScanner) (domain.WalletChainTransaction, error) {
	var tx domain.WalletChainTransaction
	if err := row.Scan(&tx.ID, &tx.UserID, &tx.RandomID, &tx.MsgHash, &tx.PeerUserID, &tx.PeerAddress,
		&tx.Comment, &tx.AmountNanoton, &tx.Incoming, &tx.Date, &tx.StakingAction); err != nil {
		return domain.WalletChainTransaction{}, err
	}
	return tx, nil
}

func (s *WalletChainTransactionStore) RecordWalletChainTransaction(ctx context.Context, tx domain.WalletChainTransaction) error {
	if s == nil || s.db == nil || tx.UserID <= 0 {
		return domain.ErrWalletProofInvalid
	}
	if tx.RandomID != 0 {
		_, err := s.db.Exec(ctx, `INSERT INTO wallet_chain_transactions
(user_id,random_id,msg_hash,peer_user_id,peer_address,comment,amount_nanoton,incoming,date,staking_action)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
ON CONFLICT (user_id, random_id) WHERE random_id <> 0 DO UPDATE SET
msg_hash=EXCLUDED.msg_hash,peer_user_id=EXCLUDED.peer_user_id,peer_address=EXCLUDED.peer_address,
comment=EXCLUDED.comment,amount_nanoton=EXCLUDED.amount_nanoton,incoming=EXCLUDED.incoming,date=EXCLUDED.date,
staking_action=EXCLUDED.staking_action`,
			tx.UserID, tx.RandomID, tx.MsgHash, tx.PeerUserID, tx.PeerAddress, tx.Comment, tx.AmountNanoton, tx.Incoming, tx.Date, tx.StakingAction)
		if err != nil {
			return fmt.Errorf("record wallet chain transaction: %w", err)
		}
		return nil
	}
	if _, err := s.db.Exec(ctx, `INSERT INTO wallet_chain_transactions
(user_id,random_id,msg_hash,peer_user_id,peer_address,comment,amount_nanoton,incoming,date,staking_action)
VALUES($1,0,$2,$3,$4,$5,$6,$7,$8,$9)`,
		tx.UserID, tx.MsgHash, tx.PeerUserID, tx.PeerAddress, tx.Comment, tx.AmountNanoton, tx.Incoming, tx.Date, tx.StakingAction); err != nil {
		return fmt.Errorf("record wallet chain transaction: %w", err)
	}
	return nil
}

func (s *WalletChainTransactionStore) WalletChainTransactionsByIDs(ctx context.Context, userID int64, ids []string) ([]domain.WalletChainTransaction, error) {
	if s == nil || s.db == nil || userID <= 0 {
		return nil, nil
	}
	randomIDs := make([]int64, 0, len(ids))
	for _, id := range ids {
		if n, err := strconv.ParseInt(id, 10, 64); err == nil {
			randomIDs = append(randomIDs, n)
		}
	}
	if len(randomIDs) == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(ctx, `SELECT `+walletChainTransactionColumns+` FROM wallet_chain_transactions
WHERE user_id=$1 AND random_id = ANY($2)`, userID, randomIDs)
	if err != nil {
		return nil, fmt.Errorf("load wallet chain transactions: %w", err)
	}
	return scanWalletChainTransactions(rows)
}

func (s *WalletChainTransactionStore) WalletChainTransactionsByMsgHash(ctx context.Context, userID int64, hashes []string) ([]domain.WalletChainTransaction, error) {
	if s == nil || s.db == nil || userID <= 0 || len(hashes) == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(ctx, `SELECT `+walletChainTransactionColumns+` FROM wallet_chain_transactions
WHERE user_id=$1 AND msg_hash = ANY($2)`, userID, hashes)
	if err != nil {
		return nil, fmt.Errorf("load wallet chain transactions by hash: %w", err)
	}
	return scanWalletChainTransactions(rows)
}

type walletChainRows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}

func scanWalletChainTransactions(rows walletChainRows) ([]domain.WalletChainTransaction, error) {
	defer func() {
		if closer, ok := rows.(interface{ Close() }); ok {
			closer.Close()
		}
	}()
	out := make([]domain.WalletChainTransaction, 0)
	for rows.Next() {
		tx, err := scanWalletChainTransaction(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, tx)
	}
	return out, rows.Err()
}
