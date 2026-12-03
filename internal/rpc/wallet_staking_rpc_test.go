package rpc

import (
	"context"
	"strings"
	"testing"

	"github.com/iamxvbaba/td/bin"
	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"github.com/iamxvbaba/td/tlprofile"
	"go.uber.org/zap/zaptest"

	"telesrv/internal/domain"
	"telesrv/internal/ton"
)

// walletStakingFixture is a server-custodied wallet that advertises a staking
// backend and records the requests it receives.
type walletStakingFixture struct {
	*walletRPCFixture
	enabled      bool
	info         ton.StakingInfo
	infoErr      error
	prepared     ton.StakingPrepared
	preparedErr  error
	stakeCalls   int
	unstakeCalls int
	stakeAll     bool
	withdrawAll  bool
	gotAmount    int64
}

func (f *walletStakingFixture) StakingEnabled() bool { return f.enabled }

func (f *walletStakingFixture) GetStakingInfo(context.Context, int64) (ton.StakingInfo, error) {
	if f.infoErr != nil {
		return ton.StakingInfo{}, f.infoErr
	}
	return f.info, nil
}

func (f *walletStakingFixture) Stake(_ context.Context, _ int64, stakeAll bool, amount int64) (ton.StakingPrepared, error) {
	f.stakeCalls++
	f.stakeAll = stakeAll
	f.gotAmount = amount
	if f.preparedErr != nil {
		return ton.StakingPrepared{}, f.preparedErr
	}
	return f.prepared, nil
}

func (f *walletStakingFixture) Unstake(_ context.Context, _ int64, withdrawAll bool, amount int64) (ton.StakingPrepared, error) {
	f.unstakeCalls++
	f.withdrawAll = withdrawAll
	f.gotAmount = amount
	if f.preparedErr != nil {
		return ton.StakingPrepared{}, f.preparedErr
	}
	return f.prepared, nil
}

func newWalletStakingFixture(enabled bool) *walletStakingFixture {
	return &walletStakingFixture{
		walletRPCFixture: &walletRPCFixture{links: []domain.WalletLink{{
			UserID: 42, Address: "EQ-owner", PublicKey: make([]byte, 32),
		}}},
		enabled: enabled,
	}
}

func dispatchWallet236(t *testing.T, r *Router, req bin.Object) (any, error) {
	t.Helper()
	ctx := WithAuthKeyID(WithUserID(context.Background(), 42), [8]byte{1})
	body := encodeExactLayerRPC(t, tlprofile.ProfileCanonical, req)
	admitted, err := r.AdmitLayer(tlprofile.ProfileCanonical, &body, tlprofile.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	result, _, err := r.DispatchAdmitted(ctx, [8]byte{1}, 1, 0, 1, admitted)
	if err != nil {
		return nil, err
	}
	var out bin.Buffer
	if err := result.Encode(&out); err != nil {
		t.Fatal(err)
	}
	decoded, err := tlprofile.DecodeObject(tlprofile.ProfileCanonical, &out, tlprofile.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	return decoded, nil
}

func TestWalletGetStakingInfoShape(t *testing.T) {
	f := newWalletStakingFixture(true)
	f.info = ton.StakingInfo{
		Halted: true, DepositsClosed: true, Apr: 0.08,
		Staked: 2_000_000_000, Available: 3_000_000_000, PendingTon: 1_000_000, RoundClosesAt: 1_800_003_600,
	}
	r := New(Config{}, Deps{Wallet: f}, zaptest.NewLogger(t), clock.System)
	out, err := dispatchWallet236(t, r, &tg.WalletGetStakingInfoRequest{})
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	info, ok := out.(*tg.WalletStakingInfo)
	if !ok {
		t.Fatalf("result = %T, want *tg.WalletStakingInfo", out)
	}
	if !info.Halted || !info.DepositsClosed || info.Apr != 0.08 || info.Staked != 2_000_000_000 ||
		info.Available != 3_000_000_000 || info.PendingTon != 1_000_000 || info.RoundClosesAt != 1_800_003_600 {
		t.Fatalf("info = %+v", info)
	}
}

func TestWalletStakeAndUnstakeDispatch(t *testing.T) {
	f := newWalletStakingFixture(true)
	f.prepared = ton.StakingPrepared{Destination: "EQ-pool", Value: 4_000_000_000, Body: []byte{1, 2, 3, 4}, Action: ton.StakingActionDeposit}
	r := New(Config{}, Deps{Wallet: f}, zaptest.NewLogger(t), clock.System)

	out, err := dispatchWallet236(t, r, &tg.WalletStakeRequest{StakeAll: true, Amount: 4_000_000_000})
	if err != nil {
		t.Fatalf("stake: %v", err)
	}
	prepared, ok := out.(*tg.WalletStakingPrepared)
	if !ok || prepared.Destination != "EQ-pool" || prepared.Value != 4_000_000_000 || len(prepared.Body) != 4 {
		t.Fatalf("prepared = %#v", out)
	}
	if f.stakeCalls != 1 || !f.stakeAll || f.gotAmount != 4_000_000_000 {
		t.Fatalf("stake request calls=%d all=%v amount=%d", f.stakeCalls, f.stakeAll, f.gotAmount)
	}

	f.prepared = ton.StakingPrepared{Destination: "EQ-pool", Value: 1_000_000_000, Body: []byte{9}, Action: ton.StakingActionWithdraw}
	out, err = dispatchWallet236(t, r, &tg.WalletUnstakeRequest{Amount: 1_000_000_000})
	if err != nil {
		t.Fatalf("unstake: %v", err)
	}
	if _, ok := out.(*tg.WalletStakingPrepared); !ok {
		t.Fatalf("unstake result = %T", out)
	}
	if f.unstakeCalls != 1 || f.withdrawAll || f.gotAmount != 1_000_000_000 {
		t.Fatalf("unstake request calls=%d all=%v amount=%d", f.unstakeCalls, f.withdrawAll, f.gotAmount)
	}
}

func TestWalletStakingRejectsBadInput(t *testing.T) {
	f := newWalletStakingFixture(true)
	r := New(Config{}, Deps{Wallet: f}, zaptest.NewLogger(t), clock.System)
	if _, err := dispatchWallet236(t, r, &tg.WalletStakeRequest{Amount: 0}); !strings.Contains(err.Error(), "INPUT_REQUEST_INVALID") {
		t.Fatalf("zero stake err = %v, want INPUT_REQUEST_INVALID", err)
	}
	if _, err := dispatchWallet236(t, r, &tg.WalletUnstakeRequest{Amount: -5}); !strings.Contains(err.Error(), "INPUT_REQUEST_INVALID") {
		t.Fatalf("negative unstake err = %v, want INPUT_REQUEST_INVALID", err)
	}
	if f.stakeCalls != 0 || f.unstakeCalls != 0 {
		t.Fatalf("invalid input reached the backend: %d/%d", f.stakeCalls, f.unstakeCalls)
	}
}

func TestWalletStakingUnavailableWithoutBackend(t *testing.T) {
	f := newWalletStakingFixture(false)
	r := New(Config{}, Deps{Wallet: f}, zaptest.NewLogger(t), clock.System)
	if _, err := dispatchWallet236(t, r, &tg.WalletGetStakingInfoRequest{}); !tgerr.Is(err, "STAKING_UNAVAILABLE") {
		t.Fatalf("info err = %v, want STAKING_UNAVAILABLE", err)
	}
	if _, err := dispatchWallet236(t, r, &tg.WalletStakeRequest{Amount: 1}); !tgerr.Is(err, "STAKING_UNAVAILABLE") {
		t.Fatalf("stake err = %v, want STAKING_UNAVAILABLE", err)
	}
}

func TestWalletStakingRequiresAuthentication(t *testing.T) {
	f := newWalletStakingFixture(true)
	r := New(Config{}, Deps{Wallet: f}, zaptest.NewLogger(t), clock.System)
	body := encodeExactLayerRPC(t, tlprofile.ProfileCanonical, &tg.WalletStakeRequest{Amount: 1})
	admitted, err := r.AdmitLayer(tlprofile.ProfileCanonical, &body, tlprofile.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.DispatchAdmitted(context.Background(), [8]byte{}, 0, 0, 0, admitted); !tgerr.Is(err, "AUTH_KEY_UNREGISTERED") {
		t.Fatalf("unauthenticated err = %v, want AUTH_KEY_UNREGISTERED", err)
	}
	if f.stakeCalls != 0 {
		t.Fatalf("unauthenticated request reached the backend")
	}
}

func TestWalletStakingErrorMapping(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{ton.ErrStakingInsufficient, "BALANCE_TOO_LOW"},
		{ton.ErrStakingDisabled, "STAKING_UNAVAILABLE"},
		{ton.ErrStakingHalted, "STAKING_UNAVAILABLE"},
		{ton.ErrStakingInputInvalid, "INPUT_REQUEST_INVALID"},
		{ton.ErrUnavailable, "WALLET_PROVIDER_UNAVAILABLE"},
		{domain.ErrWalletProofInvalid, "WALLET_PROOF_INVALID"},
	}
	for _, tc := range cases {
		if err := stakingRPCError(tc.err); !tgerr.Is(err, tc.want) {
			t.Errorf("stakingRPCError(%v) = %v, want %s", tc.err, err, tc.want)
		}
	}
}
