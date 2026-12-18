package donations

import (
	"context"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"go.uber.org/zap/zaptest"

	"telesrv/internal/domain"
)

type noAddressDonationStore struct {
	*orphanTestStore
}

func (s *noAddressDonationStore) DonationAddressForUser(context.Context, int64) (domain.DonationAddress, bool, error) {
	return domain.DonationAddress{}, false, nil
}

func TestRefreshConfirmationsDefersWithMissingTokenOrAddress(t *testing.T) {
	address := common.HexToAddress("0x1111111111111111111111111111111111111111")
	tx := types.NewTx(&types.LegacyTx{To: &address, Value: big.NewInt(100)})
	header := &types.Header{Number: big.NewInt(10)}
	chainReader := verificationChain{
		tx:     tx,
		header: header,
		receipt: &types.Receipt{
			Status: types.ReceiptStatusSuccessful, TxHash: tx.Hash(), BlockNumber: big.NewInt(10), BlockHash: header.Hash(),
		},
	}
	chain := domain.DonationChain{Key: "test", NativeDecimals: 18, ConfirmationsRequired: 3}

	// A removed/renamed token config is transient configuration drift, not proof
	// of an invalid ERC-20 deposit.
	base := &orphanTestStore{
		address: domain.DonationAddress{UserID: 7, Address: address.Hex()},
		pending: []domain.DonationDeposit{{
			ID: 1, UserID: 7, ChainKey: "test", TokenSymbol: "USDT", TxHash: tx.Hash().Hex(),
			LogIndex: 0, BlockNumber: 10, AmountRaw: "100", Status: domain.DonationDepositPending,
		}},
	}
	svc := &Service{store: base}
	for pass := 0; pass < 3; pass++ {
		if err := svc.refreshConfirmationsAndCredit(context.Background(), chainReader, chain, 12, zaptest.NewLogger(t)); err != nil {
			t.Fatalf("missing token pass %d: %v", pass, err)
		}
	}
	if len(base.orphaned) != 0 || len(base.credits) != 0 {
		t.Fatalf("missing token orphaned=%v credits=%v, want deferred", base.orphaned, base.credits)
	}

	// A single missing address assignment must not abort processing for the rest
	// of the chain, nor orphan its deposit.
	noAddress := &noAddressDonationStore{orphanTestStore: &orphanTestStore{
		address: domain.DonationAddress{UserID: 7, Address: address.Hex()},
		pending: []domain.DonationDeposit{{
			ID: 2, UserID: 7, ChainKey: "test", TxHash: tx.Hash().Hex(),
			LogIndex: -1, BlockNumber: 10, AmountRaw: "100", Status: domain.DonationDepositPending,
		}},
	}}
	svc = &Service{store: noAddress}
	if err := svc.refreshConfirmationsAndCredit(context.Background(), chainReader, chain, 12, zaptest.NewLogger(t)); err != nil {
		t.Fatalf("missing address refresh: %v", err)
	}
	if len(noAddress.orphaned) != 0 || len(noAddress.updated) != 0 {
		t.Fatalf("missing address orphaned=%v updated=%v, want skipped", noAddress.orphaned, noAddress.updated)
	}
}

func TestRefreshConfirmationsIgnoresZeroStarDepositOnce(t *testing.T) {
	address := common.HexToAddress("0x3333333333333333333333333333333333333333")
	tx := types.NewTx(&types.LegacyTx{To: &address, Value: big.NewInt(1)})
	header := &types.Header{Number: big.NewInt(10)}
	chainReader := verificationChain{
		tx:     tx,
		header: header,
		receipt: &types.Receipt{
			Status: types.ReceiptStatusSuccessful, TxHash: tx.Hash(), BlockNumber: big.NewInt(10), BlockHash: header.Hash(),
		},
	}
	chain := domain.DonationChain{Key: "test", NativeDecimals: 18, ConfirmationsRequired: 3, ManualUSDRateMicros: 1_000_000}
	store := &orphanTestStore{
		address: domain.DonationAddress{UserID: 7, Address: address.Hex()},
		confirmed: []domain.DonationDeposit{{
			ID: 9, UserID: 7, ChainKey: "test", TxHash: tx.Hash().Hex(), LogIndex: -1, BlockNumber: 10,
			AmountRaw: "1", Status: domain.DonationDepositConfirmed,
		}},
	}
	svc := &Service{store: store}
	for pass := 0; pass < 3; pass++ {
		if err := svc.refreshConfirmationsAndCredit(context.Background(), chainReader, chain, 12, zaptest.NewLogger(t)); err != nil {
			t.Fatalf("zero-star pass %d: %v", pass, err)
		}
	}
	if len(store.ignored) != 1 || store.ignored[0] != 9 {
		t.Fatalf("ignored deposits = %v, want once for deposit 9", store.ignored)
	}
	if len(store.confirmed) != 0 || len(store.credits) != 0 {
		t.Fatalf("confirmed=%v credits=%v, want deposit removed and never credited", store.confirmed, store.credits)
	}
}
