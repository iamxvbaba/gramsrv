package ton

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tvm/cell"
)

// Staking-pool boundary for the Layer 236 wallet staking family
// (wallet.getStakingInfo / wallet.stake / wallet.unstake).
//
// Telegram runs its own closed staking contract; a self-hosted telesrv cannot
// produce bodies that contract understands. So this file declares telesrv's own
// staking-pool ABI - a single pool contract that escrows deposits per staker -
// exactly the way giftmarket.go declares the name marketplace contract. The
// offline simulator applies these bodies fully; the real client builds the
// prepared transaction for the configured pool and reads staking state through
// the pool's get_staking_info get-method (see staking_client.go), falling back
// to unavailable when a deployment's pool does not implement that read.
var (
	// ErrStakingDisabled reports that no staking-pool contract is configured.
	ErrStakingDisabled = errors.New("ton staking pool not configured")
	// ErrStakingInputInvalid reports a malformed staking request or body.
	ErrStakingInputInvalid = errors.New("ton staking input invalid")
	// ErrStakingHalted reports a pool that is temporarily not accepting actions.
	ErrStakingHalted = errors.New("ton staking pool halted")
	// ErrStakingDepositsClosed reports a pool that no longer accepts deposits.
	ErrStakingDepositsClosed = errors.New("ton staking deposits are closed")
	// ErrStakingInsufficient reports a stake/withdraw the pool or wallet cannot cover.
	ErrStakingInsufficient = errors.New("ton staking insufficient balance")
)

// Staking-pool opcodes. Each body is op(32) || query_id(64) || owner(addr) || amount(coins).
const (
	// StakingDepositOp deposits value into the owner's stake.
	StakingDepositOp uint32 = 0x53544b44 // "STKD"
	// StakingWithdrawOp withdraws value from the owner's stake.
	StakingWithdrawOp uint32 = 0x53544b57 // "STKW"
)

// StakingAction names the ledger action a prepared operation represents.
type StakingAction string

const (
	// StakingActionDeposit is a new stake.
	StakingActionDeposit StakingAction = "deposit"
	// StakingActionWithdraw is an executed withdrawal.
	StakingActionWithdraw StakingAction = "withdraw"
	// StakingActionWithdrawPending is a withdrawal queued for a later round.
	StakingActionWithdrawPending StakingAction = "withdraw_pending"
)

// StakingInfo is one account's view of the pool, mirroring walletStakingInfo#77f36bf3.
type StakingInfo struct {
	// Halted reports a pool that is not processing actions this round.
	Halted bool
	// DepositsClosed reports a pool that no longer accepts new deposits.
	DepositsClosed bool
	// Apr is the annual percentage rate as a fraction (0.05 is 5%).
	Apr float64
	// Staked is the owner's current stake in nanoton.
	Staked int64
	// Available is the owner's spendable balance in nanoton.
	Available int64
	// PendingTon is a queued withdrawal in nanoton.
	PendingTon int64
	// RoundClosesAt is the unix time the current staking round closes.
	RoundClosesAt int
	// DailyProfit, MonthlyProfit and EarnedTotal are the Layer 238
	// walletStakingInfo profit fields in nanoton. They are optional on the wire;
	// FillProfitEstimates derives the daily/monthly estimates from Apr and
	// Staked when the backend does not report them.
	DailyProfit   int64
	MonthlyProfit int64
	EarnedTotal   int64
}

// FillProfitEstimates derives the daily and monthly profit estimates from the
// current stake and APR when the backend did not provide them. A non-positive
// stake or APR leaves them untouched (the wire fields stay absent).
func (i *StakingInfo) FillProfitEstimates() {
	if i == nil || i.Staked <= 0 || i.Apr <= 0 {
		return
	}
	if i.DailyProfit == 0 {
		i.DailyProfit = int64(math.Round(float64(i.Staked) * i.Apr / 365))
	}
	if i.MonthlyProfit == 0 {
		i.MonthlyProfit = int64(math.Round(float64(i.Staked) * i.Apr / 12))
	}
}

// StakingPrepared is the unsigned pool transaction a wallet signs, mirroring
// walletStakingPrepared#3ea23faf. Action is internal metadata (which ledger
// action the prepared transaction represents); it is not part of the TL type.
type StakingPrepared struct {
	Destination string
	Value       int64
	Body        []byte
	Action      StakingAction
}

// StakingRequest identifies one stake or unstake.
type StakingRequest struct {
	// Owner is the staker's wallet address (the message source is not enough for
	// a pool that escrows per staker).
	Owner string
	// QueryID is the caller's idempotency/attribution id carried in the body.
	QueryID uint64
	// Amount is in nanoton.
	Amount int64
}

// StakingBackend is the seam the wallet service depends on. It reports the
// pool's state for an owner and builds the prepared deposit/withdraw
// transaction (destination, value, body) the client signs.
type StakingBackend interface {
	// StakingPoolAddress is the configured pool contract, or empty when disabled.
	StakingPoolAddress() string
	// StakingInfo reports the pool state as seen for one owner.
	StakingInfo(ctx context.Context, owner string) (StakingInfo, error)
	// PrepareStake builds the unsigned deposit transaction for the owner.
	PrepareStake(ctx context.Context, req StakingRequest) (StakingPrepared, error)
	// PrepareUnstake builds the unsigned withdrawal transaction for the owner.
	PrepareUnstake(ctx context.Context, req StakingRequest) (StakingPrepared, error)
}

// StakingConfigurer is implemented by chains whose pool contract can be
// configured after construction (the offline simulator and the real client).
type StakingConfigurer interface {
	SetStakingPoolAddress(raw string)
}

// BuildStakingBody assembles a pool body. amount is a coin value so the pool
// can attribute the deposit/withdrawal to owner; the attached message value
// carries the same figure.
func BuildStakingBody(op uint32, queryID uint64, owner *address.Address, amount int64) (*cell.Cell, error) {
	switch op {
	case StakingDepositOp, StakingWithdrawOp:
	default:
		return nil, fmt.Errorf("%w: unknown op %#x", ErrStakingInputInvalid, op)
	}
	if owner == nil || amount <= 0 {
		return nil, ErrStakingInputInvalid
	}
	return cell.BeginCell().
		MustStoreUInt(uint64(op), 32).
		MustStoreUInt(queryID, 64).
		MustStoreAddr(owner).
		MustStoreCoins(uint64(amount)).
		EndCell(), nil
}

// BuildStakingDepositBody assembles a deposit body.
func BuildStakingDepositBody(queryID uint64, owner *address.Address, amount int64) (*cell.Cell, error) {
	return BuildStakingBody(StakingDepositOp, queryID, owner, amount)
}

// BuildStakingWithdrawBody assembles a withdrawal body.
func BuildStakingWithdrawBody(queryID uint64, owner *address.Address, amount int64) (*cell.Cell, error) {
	return BuildStakingBody(StakingWithdrawOp, queryID, owner, amount)
}

// StakingMessage is a decoded pool body. ok=false from ParseStakingBody means
// the body is not a staking opcode.
type StakingMessage struct {
	Op      uint32
	QueryID uint64
	Owner   *address.Address
	Amount  int64
}

// ParseStakingBody decodes a pool body.
func ParseStakingBody(body *cell.Cell) (StakingMessage, bool, error) {
	if body == nil {
		return StakingMessage{}, false, nil
	}
	p, err := body.BeginParse()
	if err != nil {
		return StakingMessage{}, false, err
	}
	rawOp, err := p.LoadUInt(32)
	if err != nil {
		return StakingMessage{}, false, nil
	}
	if rawOp != uint64(StakingDepositOp) && rawOp != uint64(StakingWithdrawOp) {
		return StakingMessage{}, false, nil
	}
	queryID, err := p.LoadUInt(64)
	if err != nil {
		return StakingMessage{}, false, err
	}
	owner, err := p.LoadAddr()
	if err != nil {
		return StakingMessage{}, false, err
	}
	amount, err := p.LoadCoins()
	if err != nil {
		return StakingMessage{}, false, err
	}
	if amount == 0 || amount > math.MaxInt64 {
		return StakingMessage{}, false, ErrStakingInputInvalid
	}
	return StakingMessage{Op: uint32(rawOp), QueryID: queryID, Owner: owner, Amount: int64(amount)}, true, nil
}

// String renders a decoded body without leaking chain internals.
func (m StakingMessage) String() string {
	return fmt.Sprintf("staking op=%#x owner=%v amount=%d query=%d", m.Op, m.Owner, m.Amount, m.QueryID)
}
