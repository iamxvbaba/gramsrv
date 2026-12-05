package offline

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tvm/cell"

	"telesrv/internal/ton"
)

// stakingAddresses returns a deterministic owner and pool address. The owner is
// derived from a wallet-engine key so it is a real mainnet address.
func stakingAddresses(t *testing.T) (string, string) {
	t.Helper()
	_, _, _, owner, _ := senderAndDest(t)
	poolHash := make([]byte, 32)
	for i := range poolHash {
		poolHash[i] = byte(0x30 + i)
	}
	return owner, address.NewAddress(0, 0, poolHash).String()
}

func TestOfflineStakingRoundTrip(t *testing.T) {
	c := New(ton.NetworkMainnet)
	owner, pool := stakingAddresses(t)
	c.SetStakingPoolAddress(pool)
	c.SetStakingPoolParams(0.07, time.Hour, time.Unix(1_800_000_000, 0))
	if err := c.Credit(owner, 10_000_000_000); err != nil {
		t.Fatalf("credit: %v", err)
	}

	ctx := context.Background()
	info, err := c.StakingInfo(ctx, owner)
	if err != nil {
		t.Fatalf("info: %v", err)
	}
	if info.Staked != 0 || info.Available != 10_000_000_000 || info.Apr != 0.07 ||
		info.RoundClosesAt != 1_800_003_600 || info.Halted || info.DepositsClosed {
		t.Fatalf("initial info = %+v", info)
	}

	prepared, err := c.PrepareStake(ctx, ton.StakingRequest{Owner: owner, QueryID: 7, Amount: 4_000_000_000})
	if err != nil {
		t.Fatalf("stake: %v", err)
	}
	if prepared.Destination != pool || prepared.Value != 4_000_000_000 || len(prepared.Body) == 0 || prepared.Action != ton.StakingActionDeposit {
		t.Fatalf("prepared stake = %+v", prepared)
	}
	// Prepare is side-effect free: the funds move only when the body is applied.
	if c.Balance(owner) != 10_000_000_000 {
		t.Fatalf("prepare stake moved funds: owner=%d", c.Balance(owner))
	}
	if action := submitStaking(t, c, owner, prepared); action != ton.StakingActionDeposit {
		t.Fatalf("applied stake action = %q", action)
	}
	if c.Balance(owner) != 6_000_000_000 || c.Balance(pool) != 4_000_000_000 {
		t.Fatalf("balances after stake owner=%d pool=%d", c.Balance(owner), c.Balance(pool))
	}
	info, _ = c.StakingInfo(ctx, owner)
	if info.Staked != 4_000_000_000 || info.Available != 6_000_000_000 {
		t.Fatalf("info after stake = %+v", info)
	}

	prepared, err = c.PrepareUnstake(ctx, ton.StakingRequest{Owner: owner, QueryID: 8, Amount: 1_500_000_000})
	if err != nil {
		t.Fatalf("unstake: %v", err)
	}
	if prepared.Action != ton.StakingActionWithdraw || prepared.Value != 1_500_000_000 {
		t.Fatalf("prepared unstake = %+v", prepared)
	}
	if action := submitStaking(t, c, owner, prepared); action != ton.StakingActionWithdraw {
		t.Fatalf("applied unstake action = %q", action)
	}
	if c.Balance(owner) != 7_500_000_000 || c.Balance(pool) != 2_500_000_000 {
		t.Fatalf("balances after unstake owner=%d pool=%d", c.Balance(owner), c.Balance(pool))
	}
	info, _ = c.StakingInfo(ctx, owner)
	if info.Staked != 2_500_000_000 || info.Available != 7_500_000_000 || info.PendingTon != 0 {
		t.Fatalf("info after unstake = %+v", info)
	}
}

func TestOfflineStakingRejectsInvalidAmountsAndConfig(t *testing.T) {
	c := New(ton.NetworkMainnet)
	owner, pool := stakingAddresses(t)
	ctx := context.Background()

	// No pool configured: every action fails closed.
	if _, err := c.StakingInfo(ctx, owner); !errors.Is(err, ton.ErrStakingDisabled) {
		t.Fatalf("info without pool err = %v", err)
	}
	if _, err := c.PrepareStake(ctx, ton.StakingRequest{Owner: owner, Amount: 1}); !errors.Is(err, ton.ErrStakingDisabled) {
		t.Fatalf("stake without pool err = %v", err)
	}

	c.SetStakingPoolAddress(pool)
	_ = c.Credit(owner, 1_000_000_000)
	if _, err := c.PrepareStake(ctx, ton.StakingRequest{Owner: owner, Amount: 2_000_000_000}); !errors.Is(err, ton.ErrStakingInsufficient) {
		t.Fatalf("over-balance stake err = %v", err)
	}
	if _, err := c.PrepareUnstake(ctx, ton.StakingRequest{Owner: owner, Amount: 1}); !errors.Is(err, ton.ErrStakingInsufficient) {
		t.Fatalf("over-stake unstake err = %v", err)
	}
	if _, err := c.PrepareStake(ctx, ton.StakingRequest{Owner: owner, Amount: 0}); !errors.Is(err, ton.ErrStakingInputInvalid) {
		t.Fatalf("zero stake err = %v", err)
	}
}

// A pool that cannot cover a withdrawal queues the whole amount and reports the
// pending action.
func TestOfflineStakingPendingWithdrawal(t *testing.T) {
	c := New(ton.NetworkMainnet)
	owner, pool := stakingAddresses(t)
	c.SetStakingPoolAddress(pool)
	ctx := context.Background()
	_ = c.Credit(owner, 5_000_000_000)
	stake, err := c.PrepareStake(ctx, ton.StakingRequest{Owner: owner, QueryID: 1, Amount: 5_000_000_000})
	if err != nil {
		t.Fatalf("stake: %v", err)
	}
	submitStaking(t, c, owner, stake)
	// Drain the pool so it cannot pay the withdrawal.
	if err := c.Debit(pool, 5_000_000_000); err != nil {
		t.Fatalf("drain pool: %v", err)
	}
	prepared, err := c.PrepareUnstake(ctx, ton.StakingRequest{Owner: owner, QueryID: 2, Amount: 5_000_000_000})
	if err != nil {
		t.Fatalf("unstake: %v", err)
	}
	if prepared.Action != ton.StakingActionWithdrawPending {
		t.Fatalf("action = %q, want withdraw_pending", prepared.Action)
	}
	if action := submitStaking(t, c, owner, prepared); action != ton.StakingActionWithdrawPending {
		t.Fatalf("applied action = %q, want withdraw_pending", action)
	}
	info, _ := c.StakingInfo(ctx, owner)
	if info.PendingTon != 5_000_000_000 || info.Staked != 0 {
		t.Fatalf("pending info = %+v", info)
	}
}

// submitStaking applies a prepared staking body the way a submitted message
// would.
func submitStaking(t *testing.T, c *Chain, owner string, prepared ton.StakingPrepared) ton.StakingAction {
	t.Helper()
	body, err := cell.FromBOC(prepared.Body)
	if err != nil {
		t.Fatalf("parse staking body: %v", err)
	}
	action, err := c.ApplyStaking(owner, body)
	if err != nil {
		t.Fatalf("apply staking: %v", err)
	}
	return action
}

// The staking body round-trips through the declared ABI and is rejected when it
// is not a staking opcode.
func TestStakingBodyRoundTrip(t *testing.T) {
	owner := address.NewAddress(0, 0, make([]byte, 32))
	body, err := ton.BuildStakingDepositBody(42, owner, 1_500_000_000)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	parsed, ok, err := ton.ParseStakingBody(body)
	if err != nil || !ok {
		t.Fatalf("parse ok=%v err=%v", ok, err)
	}
	if parsed.Op != ton.StakingDepositOp || parsed.QueryID != 42 || parsed.Amount != 1_500_000_000 || parsed.Owner == nil {
		t.Fatalf("parsed = %+v", parsed)
	}
	// A comment body (op 0) is not a staking body.
	comment := cell.BeginCell().MustStoreUInt(0, 32).MustStoreUInt(0, 64).EndCell()
	if _, ok, err := ton.ParseStakingBody(comment); err != nil || ok {
		t.Fatalf("comment parse ok=%v err=%v, want ok=false", ok, err)
	}
}

// A coin value above MaxInt64 must not wrap into a negative amount (which would
// bypass the balance guards).
func TestParseStakingBodyRejectsCoinOverflow(t *testing.T) {
	owner := address.NewAddress(0, 0, make([]byte, 32))
	body := cell.BeginCell().
		MustStoreUInt(uint64(ton.StakingDepositOp), 32).
		MustStoreUInt(0, 64).
		MustStoreAddr(owner).
		MustStoreCoins(uint64(1) << 63).
		EndCell()
	if _, ok, err := ton.ParseStakingBody(body); ok || !errors.Is(err, ton.ErrStakingInputInvalid) {
		t.Fatalf("overflow parse ok=%v err=%v, want ErrStakingInputInvalid", ok, err)
	}
}
