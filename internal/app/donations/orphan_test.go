package donations

import (
	"context"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"go.uber.org/zap/zaptest"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

type orphanTestStore struct {
	store.DonationStore
	pending   []domain.DonationDeposit
	confirmed []domain.DonationDeposit
	tokens    []domain.DonationToken
	address   domain.DonationAddress
	updated   map[string]int
	orphaned  []int64
	credits   []int64
}

func (s *orphanTestStore) PendingDonationDeposits(context.Context, string) ([]domain.DonationDeposit, error) {
	return append([]domain.DonationDeposit(nil), s.pending...), nil
}

func (s *orphanTestStore) ConfirmedUncreditedDeposits(context.Context, string, int) ([]domain.DonationDeposit, error) {
	return append([]domain.DonationDeposit(nil), s.confirmed...), nil
}

func (s *orphanTestStore) DonationTokens(context.Context, string) ([]domain.DonationToken, error) {
	return append([]domain.DonationToken(nil), s.tokens...), nil
}

func (s *orphanTestStore) DonationAddressForUser(context.Context, int64) (domain.DonationAddress, bool, error) {
	return s.address, true, nil
}

func (s *orphanTestStore) UpdateDonationDepositConfirmations(_ context.Context, _, txHash string, _ int, confirmations int) (domain.DonationDeposit, error) {
	if s.updated == nil {
		s.updated = make(map[string]int)
	}
	s.updated[txHash] = confirmations
	return domain.DonationDeposit{TxHash: txHash, Confirmations: confirmations}, nil
}

func (s *orphanTestStore) OrphanDonationDeposit(_ context.Context, depositID int64) (bool, error) {
	s.orphaned = append(s.orphaned, depositID)
	for i := range s.pending {
		if s.pending[i].ID == depositID {
			s.pending = append(s.pending[:i], s.pending[i+1:]...)
			return true, nil
		}
	}
	for i := range s.confirmed {
		if s.confirmed[i].ID == depositID {
			s.confirmed = append(s.confirmed[:i], s.confirmed[i+1:]...)
			return true, nil
		}
	}
	return false, nil
}

func (s *orphanTestStore) CreditDonationDeposit(_ context.Context, depositID int64, _ int64, _ int64, _ int) (domain.DonationDeposit, bool, error) {
	s.credits = append(s.credits, depositID)
	return domain.DonationDeposit{ID: depositID, Status: domain.DonationDepositCredited}, true, nil
}

func TestRefreshConfirmationsOrphansReorgedDeposits(t *testing.T) {
	address := common.HexToAddress("0x1111111111111111111111111111111111111111")
	tx := types.NewTx(&types.LegacyTx{To: &address, Value: big.NewInt(100)})
	header := &types.Header{Number: big.NewInt(10)}
	canonicalChain := verificationChain{
		tx:     tx,
		header: header,
		receipt: &types.Receipt{
			Status: types.ReceiptStatusSuccessful, TxHash: tx.Hash(), BlockNumber: big.NewInt(10), BlockHash: header.Hash(),
		},
	}
	reorgedChain := verificationChain{missing: true}
	store := &orphanTestStore{
		address: domain.DonationAddress{UserID: 7, Address: address.Hex()},
		pending: []domain.DonationDeposit{
			{ID: 1, UserID: 7, ChainKey: "test", TxHash: tx.Hash().Hex(), LogIndex: -1, BlockNumber: 10, AmountRaw: "100", Status: domain.DonationDepositPending},
			{ID: 2, UserID: 7, ChainKey: "test", TxHash: "0xdead", LogIndex: -1, BlockNumber: 10, AmountRaw: "100", Status: domain.DonationDepositPending},
		},
		confirmed: []domain.DonationDeposit{
			{ID: 3, UserID: 7, ChainKey: "test", TxHash: "0xbeef", LogIndex: -1, BlockNumber: 10, AmountRaw: "100", Status: domain.DonationDepositConfirmed},
		},
	}
	svc := &Service{store: store}
	chain := domain.DonationChain{Key: "test", NativeDecimals: 18, ConfirmationsRequired: 3}
	for pass := 1; pass <= depositMissingOrphanThreshold; pass++ {
		if err := svc.refreshConfirmationsAndCredit(context.Background(), reorgedChain, chain, 12, zaptest.NewLogger(t)); err != nil {
			t.Fatalf("reorg pass %d: %v", pass, err)
		}
		if pass < depositMissingOrphanThreshold && len(store.orphaned) != 0 {
			t.Fatalf("pass %d orphaned=%v, want transient NotFound deferred", pass, store.orphaned)
		}
	}
	if len(store.orphaned) != 3 || len(store.credits) != 0 {
		t.Fatalf("reorg pass orphaned=%v credits=%v, want all three deposits orphaned and nothing credited", store.orphaned, store.credits)
	}
	if len(store.updated) != 0 {
		t.Fatalf("reorg pass confirmations updates = %v, want none for non-canonical deposits", store.updated)
	}

	// A still-canonical pending transfer advances confirmations and is not orphaned.
	store = &orphanTestStore{
		address: domain.DonationAddress{UserID: 7, Address: address.Hex()},
		pending: []domain.DonationDeposit{
			{ID: 1, UserID: 7, ChainKey: "test", TxHash: tx.Hash().Hex(), LogIndex: -1, BlockNumber: 10, AmountRaw: "100", Status: domain.DonationDepositPending},
		},
	}
	svc = &Service{store: store}
	if err := svc.refreshConfirmationsAndCredit(context.Background(), canonicalChain, chain, 12, zaptest.NewLogger(t)); err != nil {
		t.Fatalf("canonical pass: %v", err)
	}
	if len(store.orphaned) != 0 || store.updated[tx.Hash().Hex()] != 3 {
		t.Fatalf("canonical pass orphaned=%v updated=%v, want no orphan and 3 confirmations", store.orphaned, store.updated)
	}
}

func TestRefreshConfirmationsDefersDepthPendingConfirmedDeposit(t *testing.T) {
	address := common.HexToAddress("0x1111111111111111111111111111111111111111")
	tx := types.NewTx(&types.LegacyTx{To: &address, Value: big.NewInt(100)})
	header := &types.Header{Number: big.NewInt(10)}
	canonicalChain := verificationChain{
		tx:     tx,
		header: header,
		receipt: &types.Receipt{
			Status: types.ReceiptStatusSuccessful, TxHash: tx.Hash(), BlockNumber: big.NewInt(10), BlockHash: header.Hash(),
		},
	}
	store := &orphanTestStore{
		address: domain.DonationAddress{UserID: 7, Address: address.Hex()},
		confirmed: []domain.DonationDeposit{
			{ID: 3, UserID: 7, ChainKey: "test", TxHash: tx.Hash().Hex(), LogIndex: -1, BlockNumber: 10, AmountRaw: "100", Status: domain.DonationDepositConfirmed},
		},
	}
	svc := &Service{store: store}
	chain := domain.DonationChain{Key: "test", NativeDecimals: 18, ConfirmationsRequired: 3}
	// latest=10 gives only 1 confirmation, below the required depth 3.
	if err := svc.refreshConfirmationsAndCredit(context.Background(), canonicalChain, chain, 10, zaptest.NewLogger(t)); err != nil {
		t.Fatalf("depth-pending pass: %v", err)
	}
	if len(store.orphaned) != 0 || len(store.credits) != 0 {
		t.Fatalf("depth-pending pass orphaned=%v credits=%v, want defer without orphan/credit", store.orphaned, store.credits)
	}
}
