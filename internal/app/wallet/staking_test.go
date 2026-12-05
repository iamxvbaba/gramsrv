package wallet

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"path/filepath"
	"testing"

	"telesrv/internal/domain"
	"telesrv/internal/testenv"
	"telesrv/internal/ton"
)

type stubStaking struct {
	pool            string
	info            ton.StakingInfo
	infoErr         error
	stakePrepared   ton.StakingPrepared
	unstakePrepared ton.StakingPrepared
	prepareErr      error
	gotRequest      ton.StakingRequest
	stakeCalls      int
	unstakeCalls    int
}

func (s *stubStaking) StakingPoolAddress() string { return s.pool }

func (s *stubStaking) StakingInfo(context.Context, string) (ton.StakingInfo, error) {
	if s.infoErr != nil {
		return ton.StakingInfo{}, s.infoErr
	}
	return s.info, nil
}

func (s *stubStaking) PrepareStake(_ context.Context, req ton.StakingRequest) (ton.StakingPrepared, error) {
	s.stakeCalls++
	s.gotRequest = req
	if s.prepareErr != nil {
		return ton.StakingPrepared{}, s.prepareErr
	}
	return s.stakePrepared, nil
}

func (s *stubStaking) PrepareUnstake(_ context.Context, req ton.StakingRequest) (ton.StakingPrepared, error) {
	s.unstakeCalls++
	s.gotRequest = req
	if s.prepareErr != nil {
		return ton.StakingPrepared{}, s.prepareErr
	}
	return s.unstakePrepared, nil
}

type recordingStakingLedger struct {
	records []domain.WalletChainTransaction
	err     error
}

func (l *recordingStakingLedger) RecordWalletChainTransaction(_ context.Context, tx domain.WalletChainTransaction) error {
	l.records = append(l.records, tx)
	return l.err
}

// stakingService builds a wallet with a server-custodied key and the given
// staking backend/ledger.
func stakingService(t *testing.T, backend ton.StakingBackend, ledger StakingLedger, balance int64) (*Service, domain.WalletLink) {
	t.Helper()
	testenv.RequiresPOSIX(t)
	dir := t.TempDir()
	store, err := NewFileStore(filepath.Join(dir, "wallet"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	keys, err := LoadOrCreateKeyCipher(filepath.Join(dir, "keys.key"))
	if err != nil {
		t.Fatal(err)
	}
	opts := []ServiceOption{
		WithBalanceSource(TONLedgerBalanceSource(func(context.Context, int64) (int64, error) { return balance, nil })),
		WithKeyCipher(keys),
	}
	if backend != nil {
		opts = append(opts, WithStaking(backend))
	}
	if ledger != nil {
		opts = append(opts, WithStakingLedger(ledger))
	}
	service := NewService(store, nil, "wallet.test", opts...)
	ctx := context.Background()
	if _, err := service.GetProofChallenge(ctx, 42, [8]byte{1}); err != nil {
		t.Fatal(err)
	}
	link, _, err := service.Create(ctx, 42, [8]byte{1}, false)
	if err != nil {
		t.Fatal(err)
	}
	return service, link
}

func TestWalletStakeAllUsesBalanceAndRecordsLedger(t *testing.T) {
	backend := &stubStaking{
		pool:          "EQ-pool",
		stakePrepared: ton.StakingPrepared{Destination: "EQ-pool", Value: 5_000_000_000, Body: []byte{1, 2, 3}, Action: ton.StakingActionDeposit},
	}
	ledger := &recordingStakingLedger{}
	service, link := stakingService(t, backend, ledger, 5_000_000_000)

	prepared, err := service.Stake(context.Background(), 42, true, 0)
	if err != nil {
		t.Fatalf("stake: %v", err)
	}
	if prepared.Destination != "EQ-pool" || prepared.Value != 5_000_000_000 || len(prepared.Body) == 0 {
		t.Fatalf("prepared = %+v", prepared)
	}
	if backend.stakeCalls != 1 || backend.gotRequest.Amount != 5_000_000_000-stakingFeeHeadroomNanoton || backend.gotRequest.Owner != link.Address {
		t.Fatalf("backend request = %+v calls=%d", backend.gotRequest, backend.stakeCalls)
	}
	if len(ledger.records) != 1 {
		t.Fatalf("ledger records = %d, want 1", len(ledger.records))
	}
	record := ledger.records[0]
	hash := sha256.Sum256(prepared.Body)
	// stake_all stakes the balance minus the network-fee headroom.
	if record.UserID != 42 || record.StakingAction != "deposit" || record.AmountNanoton != -(5_000_000_000-stakingFeeHeadroomNanoton) ||
		record.Incoming || record.PeerAddress != "EQ-pool" ||
		record.MsgHash != base64.StdEncoding.EncodeToString(hash[:]) {
		t.Fatalf("ledger record = %+v", record)
	}
}

func TestWalletStakeAmountValidation(t *testing.T) {
	backend := &stubStaking{pool: "EQ-pool"}
	service, _ := stakingService(t, backend, nil, 5_000_000_000)
	ctx := context.Background()

	if _, err := service.Stake(ctx, 42, false, 6_000_000_000); !errors.Is(err, ton.ErrStakingInsufficient) {
		t.Fatalf("over-balance err = %v, want ErrStakingInsufficient", err)
	}
	if _, err := service.Stake(ctx, 42, false, 0); !errors.Is(err, ErrStakingInvalidRequest) {
		t.Fatalf("zero amount err = %v, want ErrStakingInvalidRequest", err)
	}
	if backend.stakeCalls != 0 {
		t.Fatalf("invalid stakes reached the backend: %d", backend.stakeCalls)
	}
}

func TestWalletUnstakeWithdrawAllUsesStake(t *testing.T) {
	backend := &stubStaking{
		pool:            "EQ-pool",
		info:            ton.StakingInfo{Staked: 3_000_000_000},
		unstakePrepared: ton.StakingPrepared{Destination: "EQ-pool", Value: 3_000_000_000, Body: []byte{9}, Action: ton.StakingActionWithdraw},
	}
	ledger := &recordingStakingLedger{}
	service, _ := stakingService(t, backend, ledger, 0)

	prepared, err := service.Unstake(context.Background(), 42, true, 0)
	if err != nil {
		t.Fatalf("unstake: %v", err)
	}
	if prepared.Action != ton.StakingActionWithdraw || backend.gotRequest.Amount != 3_000_000_000 {
		t.Fatalf("prepared=%+v request=%+v", prepared, backend.gotRequest)
	}
	if len(ledger.records) != 1 || ledger.records[0].StakingAction != "withdraw" ||
		ledger.records[0].AmountNanoton != 3_000_000_000 || !ledger.records[0].Incoming {
		t.Fatalf("ledger records = %+v", ledger.records)
	}
}

// An imported wallet has no server-held key, so telesrv cannot sign a staking
// transaction for it.
func TestWalletStakingRejectsImportedWallet(t *testing.T) {
	testenv.RequiresPOSIX(t)
	store, err := NewFileStore(filepath.Join(t.TempDir(), "wallet"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	backend := &stubStaking{pool: "EQ-pool"}
	service := NewService(store, nil, "wallet.test",
		WithBalanceSource(TONLedgerBalanceSource(func(context.Context, int64) (int64, error) { return 5_000_000_000, nil })),
		WithStaking(backend))
	if _, _, err := bindImportedWallet(t, service); err != nil {
		t.Fatalf("bind imported: %v", err)
	}
	if _, err := service.Stake(context.Background(), 42, false, 1); !errors.Is(err, ErrChainKeyMissing) {
		t.Fatalf("imported stake err = %v, want ErrChainKeyMissing", err)
	}
	if backend.stakeCalls != 0 {
		t.Fatalf("imported stake reached the backend: %d", backend.stakeCalls)
	}
}

// A queued withdrawal has not moved funds yet: it must not be recorded as an
// incoming credit, and every staking row must carry a non-zero random_id.
func TestWalletUnstakePendingIsNotAnIncomingCredit(t *testing.T) {
	backend := &stubStaking{
		pool:            "EQ-pool",
		info:            ton.StakingInfo{Staked: 3_000_000_000},
		unstakePrepared: ton.StakingPrepared{Destination: "EQ-pool", Value: 3_000_000_000, Body: []byte{9}, Action: ton.StakingActionWithdrawPending},
	}
	ledger := &recordingStakingLedger{}
	service, _ := stakingService(t, backend, ledger, 0)
	if _, err := service.Unstake(context.Background(), 42, true, 0); err != nil {
		t.Fatalf("unstake: %v", err)
	}
	if len(ledger.records) != 1 {
		t.Fatalf("ledger records = %d, want 1", len(ledger.records))
	}
	rec := ledger.records[0]
	if rec.StakingAction != "withdraw_pending" || rec.Incoming || rec.AmountNanoton != 0 {
		t.Fatalf("pending record = %+v, want non-incoming zero amount", rec)
	}
	if rec.RandomID == 0 {
		t.Fatal("staking ledger row has no random_id")
	}
}

func TestWalletStakingUnconfiguredFailsClosed(t *testing.T) {
	service, _ := stakingService(t, nil, nil, 1_000)
	ctx := context.Background()
	if !errors.Is(mustErr(service.GetStakingInfo(ctx, 42)), ErrStakingDisabled) {
		t.Fatal("GetStakingInfo without backend did not fail closed")
	}
	if _, err := service.Stake(ctx, 42, false, 1); !errors.Is(err, ErrStakingDisabled) {
		t.Fatalf("Stake without backend err = %v, want ErrStakingDisabled", err)
	}
	if _, err := service.Unstake(ctx, 42, false, 1); !errors.Is(err, ErrStakingDisabled) {
		t.Fatalf("Unstake without backend err = %v, want ErrStakingDisabled", err)
	}
}

func mustErr(_ ton.StakingInfo, err error) error { return err }
