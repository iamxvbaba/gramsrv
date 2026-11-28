package wallet

import (
	"context"
	"hash/fnv"

	"telesrv/internal/domain"
	"telesrv/internal/ton"
)

// chainTransactionSource answers wallet.getTransactions from the real chain
// instead of the local ledger. It resolves the account's address through the
// same link store the wallet uses, then asks the chain for its movements.
type chainTransactionSource struct {
	history ton.HistoryChain
	links   func(ctx context.Context, ids []int64) ([]domain.WalletLink, error)
	balance func(ctx context.Context, address string) (int64, error)
}

// TONChainTransactionSource binds wallet history to a chain. A nil dependency
// yields a source that always reports the chain as unavailable, so a
// misconfigured deployment fails closed rather than showing an empty ledger.
func TONChainTransactionSource(history ton.HistoryChain, links func(ctx context.Context, ids []int64) ([]domain.WalletLink, error), balance func(ctx context.Context, address string) (int64, error)) TransactionSource {
	return chainTransactionSource{history: history, links: links, balance: balance}
}

func (s chainTransactionSource) AccountTransactions(ctx context.Context, userID int64, query domain.StarsTransactionQuery) (domain.TonTransactionPage, error) {
	if s.history == nil || s.links == nil {
		return domain.TonTransactionPage{}, ErrProviderUnavailable
	}
	links, err := s.links(ctx, []int64{userID})
	if err != nil {
		return domain.TonTransactionPage{}, err
	}
	if len(links) == 0 {
		return domain.TonTransactionPage{Transactions: []domain.TonTransaction{}}, nil
	}
	address := links[0].Address
	limit := query.Limit
	if limit <= 0 {
		limit = 50
	}
	moves, next, err := s.history.Transactions(ctx, address, limit, query.Offset)
	if err != nil {
		return domain.TonTransactionPage{}, err
	}
	page := domain.TonTransactionPage{NextOffset: next, Transactions: make([]domain.TonTransaction, 0, len(moves))}
	for _, move := range moves {
		incoming := move.To == address
		if query.Direction == domain.StarsTransactionDirectionIncoming && !incoming {
			continue
		}
		if query.Direction == domain.StarsTransactionDirectionOutgoing && incoming {
			continue
		}
		amount := move.AmountNanoton
		if !incoming {
			amount = -amount
		}
		page.Transactions = append(page.Transactions, domain.TonTransaction{
			ID:      transactionID(move.Hash),
			UserID:  userID,
			Amount:  amount,
			Date:    move.Date,
			Comment: move.Comment,
			Reason:  domain.StarsReasonTransfer,
			Title:   "Wallet transfer",
		})
	}
	if s.balance != nil {
		balance, err := s.balance(ctx, address)
		if err != nil {
			return domain.TonTransactionPage{}, err
		}
		page.Balance = balance
	}
	return page, nil
}

// transactionID derives a stable int64 id from a movement hash. The number is
// only an opaque handle for the client to correlate rows; it is not persisted.
func transactionID(hash string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(hash))
	return int64(h.Sum64() & 0x7fffffffffffffff)
}
