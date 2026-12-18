package donations

import (
	"context"
	"math/big"
	"testing"
	"time"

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
	blocks    map[int64]int64
	orphaned  []int64
	ignored   []int64
	credits   []int64
}

func (s *orphanTestStore) UpdateDonationDepositBlockNumber(_ context.Context, depositID, blockNumber int64) (domain.DonationDeposit, error) {
	if s.blocks == nil {
		s.blocks = make(map[int64]int64)
	}
	s.blocks[depositID] = blockNumber
	for i := range s.pending {
		if s.pending[i].ID == depositID {
			s.pending[i].BlockNumber = blockNumber
			return s.pending[i], nil
		}
	}
	for i := range s.confirmed {
		if s.confirmed[i].ID == depositID {
			s.confirmed[i].BlockNumber = blockNumber
			return s.confirmed[i], nil
		}
	}
	return domain.DonationDeposit{}, nil
}

func (s *orphanTestStore) PendingDonationDeposits(context.Context, string) ([]domain.DonationDeposit, error) {
	return append([]domain.DonationDeposit(nil), s.pending...), nil
}

func (s *orphanTestStore) ConfirmedUncreditedDeposits(context.Context, string, int) ([]domain.DonationDeposit, error) {
	return append([]domain.DonationDeposit(nil), s.confirmed...), nil
}

func (s *orphanTestStore) ConfirmedUncreditedDepositsAfter(_ context.Context, _ string, afterID int64, limit int) ([]domain.DonationDeposit, error) {
	out := make([]domain.DonationDeposit, 0, limit)
	for _, d := range s.confirmed {
		if d.ID > afterID && len(out) < limit {
			out = append(out, d)
		}
	}
	return out, nil
}

func (s *orphanTestStore) DonationTokens(context.Context, string) ([]domain.DonationToken, error) {
	return append([]domain.DonationToken(nil), s.tokens...), nil
}

func (s *orphanTestStore) DonationAddressForUser(context.Context, int64) (domain.DonationAddress, bool, error) {
	return s.address, true, nil
}

func (s *orphanTestStore) UpdateDonationDepositConfirmations(_ context.Context, _, txHash, _ string, _ int, confirmations int) (domain.DonationDeposit, error) {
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

func (s *orphanTestStore) IgnoreDonationDeposit(_ context.Context, depositID int64) (bool, error) {
	for i := range s.confirmed {
		if s.confirmed[i].ID == depositID {
			s.ignored = append(s.ignored, depositID)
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
	for pass := 1; pass <= 6; pass++ {
		if err := svc.refreshConfirmationsAndCredit(context.Background(), reorgedChain, chain, 12, zaptest.NewLogger(t)); err != nil {
			t.Fatalf("reorg pass %d: %v", pass, err)
		}
	}
	if len(store.orphaned) != 0 || len(store.credits) != 0 {
		t.Fatalf("transient NotFound orphaned=%v credits=%v, want deferred without mutation", store.orphaned, store.credits)
	}
	if len(store.updated) != 0 {
		t.Fatalf("transient NotFound confirmations updates = %v, want none", store.updated)
	}
	// Explicit invalid evidence (failed receipt) still orphans.
	failedChain := verificationChain{
		tx:     tx,
		header: &types.Header{Number: big.NewInt(10)},
		receipt: &types.Receipt{
			Status: types.ReceiptStatusFailed, TxHash: tx.Hash(), BlockNumber: big.NewInt(10),
		},
	}
	failedChain.receipt.BlockHash = failedChain.header.Hash()
	if err := svc.refreshConfirmationsAndCredit(context.Background(), failedChain, chain, 12, zaptest.NewLogger(t)); err != nil {
		t.Fatalf("invalid pass: %v", err)
	}
	if len(store.orphaned) != 3 || len(store.credits) != 0 {
		t.Fatalf("invalid pass orphaned=%v credits=%v, want structurally invalid rows orphaned without credit", store.orphaned, store.credits)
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

func TestRefreshConfirmationsCreditsDepositMovedToNewBlock(t *testing.T) {
	address := common.HexToAddress("0x1111111111111111111111111111111111111111")
	tx := types.NewTx(&types.LegacyTx{To: &address, Value: big.NewInt(100)})
	header := &types.Header{Number: big.NewInt(11)}
	movedChain := verificationChain{
		tx:     tx,
		header: header,
		receipt: &types.Receipt{
			Status: types.ReceiptStatusSuccessful, TxHash: tx.Hash(), BlockNumber: big.NewInt(11), BlockHash: header.Hash(),
		},
	}
	store := &orphanTestStore{
		address: domain.DonationAddress{UserID: 7, Address: address.Hex()},
		pending: []domain.DonationDeposit{
			{ID: 1, UserID: 7, ChainKey: "test", TxHash: tx.Hash().Hex(), LogIndex: -1, BlockNumber: 10, AmountRaw: "100", Status: domain.DonationDepositPending},
		},
	}
	svc := &Service{store: store}
	chain := domain.DonationChain{Key: "test", NativeDecimals: 18, ConfirmationsRequired: 3}
	if err := svc.refreshConfirmationsAndCredit(context.Background(), movedChain, chain, 13, zaptest.NewLogger(t)); err != nil {
		t.Fatalf("moved-block pass: %v", err)
	}
	if len(store.orphaned) != 0 {
		t.Fatalf("moved-block pass orphaned=%v, want none", store.orphaned)
	}
	if store.blocks[1] != 11 || store.updated[tx.Hash().Hex()] != 3 {
		t.Fatalf("moved-block pass blocks=%v updated=%v, want block 11 and 3 confirmations", store.blocks, store.updated)
	}
}

func TestRefreshConfirmationsOrphansPermanentlyMissingDepositAfterGrace(t *testing.T) {
	address := common.HexToAddress("0x1111111111111111111111111111111111111111")
	tx := types.NewTx(&types.LegacyTx{To: &address, Value: big.NewInt(100)})
	missingChain := verificationChain{missing: true}
	oldDetected := time.Now().Add(-missingDepositOrphanTTL - time.Minute)
	store := &orphanTestStore{
		address: domain.DonationAddress{UserID: 7, Address: address.Hex()},
		pending: []domain.DonationDeposit{
			{ID: 1, UserID: 7, ChainKey: "test", TxHash: tx.Hash().Hex(), LogIndex: -1, BlockNumber: 10, AmountRaw: "100", Status: domain.DonationDepositPending, DetectedAt: oldDetected},
			{ID: 2, UserID: 7, ChainKey: "test", TxHash: tx.Hash().Hex(), LogIndex: -1, BlockNumber: 10, AmountRaw: "100", Status: domain.DonationDepositPending, DetectedAt: time.Now()},
		},
		confirmed: []domain.DonationDeposit{
			{ID: 3, UserID: 7, ChainKey: "test", TxHash: "0xbeef", LogIndex: -1, BlockNumber: 10, AmountRaw: "100", Status: domain.DonationDepositConfirmed, DetectedAt: oldDetected},
		},
	}
	svc := &Service{store: store}
	chain := domain.DonationChain{Key: "test", NativeDecimals: 18, ConfirmationsRequired: 3}
	if err := svc.refreshConfirmationsAndCredit(context.Background(), missingChain, chain, 12, zaptest.NewLogger(t)); err != nil {
		t.Fatalf("missing pass: %v", err)
	}
	orphaned := map[int64]bool{}
	for _, id := range store.orphaned {
		orphaned[id] = true
	}
	if !orphaned[1] || !orphaned[3] || orphaned[2] {
		t.Fatalf("orphaned ids = %v, want old pending 1 and confirmed 3 orphaned, fresh 2 deferred", store.orphaned)
	}
	if len(store.credits) != 0 {
		t.Fatalf("missing deposits credited = %v, want none", store.credits)
	}
}

func TestRefreshConfirmationsDefersChangedTokenContractAsConfigDrift(t *testing.T) {
	address := common.HexToAddress("0x1111111111111111111111111111111111111111")
	oldContract := common.HexToAddress("0x2222222222222222222222222222222222222222")
	newContract := common.HexToAddress("0x3333333333333333333333333333333333333333")
	tx := types.NewTx(&types.LegacyTx{To: &oldContract, Value: big.NewInt(0)})
	header := &types.Header{Number: big.NewInt(10)}
	transferData := make([]byte, 32)
	big.NewInt(100).FillBytes(transferData)
	receipt := &types.Receipt{
		Status: types.ReceiptStatusSuccessful, TxHash: tx.Hash(), BlockNumber: big.NewInt(10), BlockHash: header.Hash(),
		Logs: []*types.Log{{
			Address: oldContract,
			Index:   3,
			Topics:  []common.Hash{erc20TransferSig, {}, common.BytesToHash(address.Bytes())},
			Data:    transferData,
		}},
	}
	chainReader := verificationChain{tx: tx, header: header, receipt: receipt}
	oldDetected := time.Now().Add(-missingDepositOrphanTTL - time.Minute)
	store := &orphanTestStore{
		address: domain.DonationAddress{UserID: 7, Address: address.Hex()},
		tokens:  []domain.DonationToken{{ChainKey: "test", Symbol: "USDT", ContractAddress: newContract.Hex(), Decimals: 6}},
		pending: []domain.DonationDeposit{{
			ID: 1, UserID: 7, ChainKey: "test", TokenSymbol: "USDT", TxHash: tx.Hash().Hex(),
			LogIndex: 3, BlockNumber: 10, AmountRaw: "100", Status: domain.DonationDepositPending, DetectedAt: oldDetected,
		}},
	}
	svc := &Service{store: store}
	chain := domain.DonationChain{Key: "test", NativeDecimals: 18, ConfirmationsRequired: 3}
	if err := svc.refreshConfirmationsAndCredit(context.Background(), chainReader, chain, 12, zaptest.NewLogger(t)); err != nil {
		t.Fatalf("contract drift pass: %v", err)
	}
	if len(store.orphaned) != 0 || len(store.credits) != 0 {
		t.Fatalf("contract drift orphaned=%v credits=%v, want deferred", store.orphaned, store.credits)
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
