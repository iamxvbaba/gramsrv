package wallet

import (
	"context"
	"crypto/ed25519"
	"errors"
	"testing"

	"telesrv/internal/domain"
	"telesrv/internal/ton"
	"telesrv/internal/ton/offline"
)

type fakeHistory struct {
	moves []ton.Transaction
	next  string
}

func (f fakeHistory) Transactions(context.Context, string, int, string) ([]ton.Transaction, string, error) {
	return f.moves, f.next, nil
}

func TestChainTransactionSourceMapsAndFilters(t *testing.T) {
	addr := "EQ-sender"
	other := "EQ-other"
	history := fakeHistory{next: "cursor", moves: []ton.Transaction{
		{From: addr, To: other, AmountNanoton: 5, Comment: "out", Date: 10},
		{From: other, To: addr, AmountNanoton: 3, Comment: "in", Date: 11},
	}}
	links := func(context.Context, []int64) ([]domain.WalletLink, error) {
		return []domain.WalletLink{{UserID: 1, Address: addr}}, nil
	}
	balance := func(context.Context, string) (int64, error) { return 42, nil }
	src := TONChainTransactionSource(history, links, balance)

	page, err := src.AccountTransactions(context.Background(), 1, domain.StarsTransactionQuery{Limit: 10})
	if err != nil {
		t.Fatalf("all: %v", err)
	}
	if len(page.Transactions) != 2 || page.Balance != 42 || page.NextOffset != "cursor" {
		t.Fatalf("unexpected page %+v", page)
	}
	if page.Transactions[0].Amount != -5 || page.Transactions[1].Amount != 3 {
		t.Fatalf("amounts wrong: %+v", page.Transactions)
	}

	in, _ := src.AccountTransactions(context.Background(), 1, domain.StarsTransactionQuery{Direction: domain.StarsTransactionDirectionIncoming})
	if len(in.Transactions) != 1 || in.Transactions[0].Amount != 3 {
		t.Fatalf("incoming filter wrong: %+v", in.Transactions)
	}
	out, _ := src.AccountTransactions(context.Background(), 1, domain.StarsTransactionQuery{Direction: domain.StarsTransactionDirectionOutgoing})
	if len(out.Transactions) != 1 || out.Transactions[0].Amount != -5 {
		t.Fatalf("outgoing filter wrong: %+v", out.Transactions)
	}
}

func TestChainTransactionSourceFailsClosed(t *testing.T) {
	links := func(context.Context, []int64) ([]domain.WalletLink, error) {
		return []domain.WalletLink{{UserID: 1, Address: "EQ-a"}}, nil
	}
	if _, err := TONChainTransactionSource(nil, links, nil).AccountTransactions(context.Background(), 1, domain.StarsTransactionQuery{}); !errors.Is(err, ErrProviderUnavailable) {
		t.Fatalf("nil history err = %v", err)
	}
	unbound := TONChainTransactionSource(fakeHistory{}, func(context.Context, []int64) ([]domain.WalletLink, error) { return nil, nil }, nil)
	page, err := unbound.AccountTransactions(context.Background(), 1, domain.StarsTransactionQuery{})
	if err != nil || len(page.Transactions) != 0 {
		t.Fatalf("unbound page = %+v err=%v", page, err)
	}
}

func TestChainHistoryEndToEndOffline(t *testing.T) {
	chain := offline.New(ton.NetworkMainnet)
	cipher := testCipher(t)
	pub, priv, _ := ed25519.GenerateKey(nil)
	sender, _ := InitialAddress(pub, false)
	otherPub, _, _ := ed25519.GenerateKey(nil)
	other, _ := InitialAddress(otherPub, false)
	if err := chain.Credit(sender.String(), 5_000_000_000); err != nil {
		t.Fatalf("credit: %v", err)
	}
	svc, err := NewChainService(chain, cipher, fakeKeyStore{key: sealedKey(t, cipher, priv)}, ton.DefaultGasPolicy(), ton.NetworkMainnet)
	if err != nil {
		t.Fatalf("chain service: %v", err)
	}
	if _, err := svc.Transfer(context.Background(), ChainTransferRequest{
		FromUserID: 1, ToAddress: other.String(), AmountNanoton: 2_000_000_000, Comment: "hi", RandomID: 1,
	}); err != nil {
		t.Fatalf("transfer: %v", err)
	}
	links := func(_ context.Context, ids []int64) ([]domain.WalletLink, error) {
		for _, id := range ids {
			if id == 1 {
				return []domain.WalletLink{{UserID: 1, Address: sender.String()}}, nil
			}
		}
		return nil, nil
	}
	balance := func(ctx context.Context, address string) (int64, error) {
		acc, err := chain.Account(ctx, address)
		return acc.BalanceNanoton, err
	}
	page, err := TONChainTransactionSource(chain, links, balance).AccountTransactions(context.Background(), 1, domain.StarsTransactionQuery{Limit: 10})
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(page.Transactions) != 1 {
		t.Fatalf("rows = %d, want 1", len(page.Transactions))
	}
	if page.Transactions[0].Amount != -2_000_000_000 || page.Transactions[0].Comment != "hi" {
		t.Fatalf("unexpected row %+v", page.Transactions[0])
	}
	if page.Balance != 3_000_000_000 {
		t.Fatalf("balance = %d, want 3000000000", page.Balance)
	}
}
