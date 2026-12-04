package offline

import (
	"context"
	"time"

	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tvm/cell"

	"telesrv/internal/ton"
)

// stakingPool is the simulator's deterministic staking pool. It tracks a total
// stake, a per-staker stake, and any withdrawal queued for a later round. It is
// a simulator, not a TVM: it understands telesrv's staking bodies and nothing
// else.
type stakingPool struct {
	address        string
	halted         bool
	depositsClosed bool
	apr            float64
	roundLength    time.Duration
	roundStart     time.Time
	totalStaked    int64
	stakers        map[string]int64
	pending        map[string]int64
}

func newStakingPool() *stakingPool {
	return &stakingPool{
		apr:         0.05,
		roundLength: 24 * time.Hour,
		roundStart:  time.Now().Truncate(time.Hour),
		stakers:     map[string]int64{},
		pending:     map[string]int64{},
	}
}

// SetStakingPoolAddress configures the staking-pool contract the simulator
// applies staking bodies for. An empty or invalid address disables staking.
func (c *Chain) SetStakingPoolAddress(raw string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.setStakingPoolAddressLocked(raw)
}

func (c *Chain) setStakingPoolAddressLocked(raw string) {
	if c.staking == nil {
		c.staking = newStakingPool()
	}
	if raw == "" {
		c.staking.address = ""
		return
	}
	addr, err := ton.ParseAddress(raw)
	if err != nil {
		c.staking.address = ""
		return
	}
	c.staking.address = addr.String()
}

// SetStakingPoolParams overrides the simulator's APR, round length and current
// round start so tests are deterministic. A non-positive round length is
// ignored.
func (c *Chain) SetStakingPoolParams(apr float64, roundLength time.Duration, roundStart time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.staking == nil {
		c.staking = newStakingPool()
	}
	c.staking.apr = apr
	if roundLength > 0 {
		c.staking.roundLength = roundLength
	}
	if !roundStart.IsZero() {
		c.staking.roundStart = roundStart
	}
}

// StakingPoolAddress returns the configured pool address, if any.
func (c *Chain) StakingPoolAddress() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.staking == nil {
		return ""
	}
	return c.staking.address
}

// StakingInfo reports the pool state for one owner.
func (c *Chain) StakingInfo(_ context.Context, owner string) (ton.StakingInfo, error) {
	key, err := ton.ParseAddress(owner)
	if err != nil {
		return ton.StakingInfo{}, ton.ErrStakingInputInvalid
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.staking == nil || c.staking.address == "" {
		return ton.StakingInfo{}, ton.ErrStakingDisabled
	}
	available := int64(0)
	if account := c.accounts[key.String()]; account != nil {
		available = account.balance
	}
	return ton.StakingInfo{
		Halted:         c.staking.halted,
		DepositsClosed: c.staking.depositsClosed,
		Apr:            c.staking.apr,
		Staked:         c.staking.stakers[key.String()],
		Available:      available,
		PendingTon:     c.staking.pending[key.String()],
		RoundClosesAt:  int(c.staking.roundStart.Add(c.staking.roundLength).Unix()),
	}, nil
}

// PrepareStake validates a deposit and builds the unsigned pool transaction. It
// has no side effects: the state changes when the returned body is submitted
// (offline, through SendExternal/ApplyStaking; online, by the signed transaction).
func (c *Chain) PrepareStake(_ context.Context, req ton.StakingRequest) (ton.StakingPrepared, error) {
	owner, err := ton.ParseAddress(req.Owner)
	if err != nil || req.Amount <= 0 {
		return ton.StakingPrepared{}, ton.ErrStakingInputInvalid
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.staking == nil || c.staking.address == "" {
		return ton.StakingPrepared{}, ton.ErrStakingDisabled
	}
	if c.staking.halted {
		return ton.StakingPrepared{}, ton.ErrStakingHalted
	}
	if c.staking.depositsClosed {
		return ton.StakingPrepared{}, ton.ErrStakingDepositsClosed
	}
	account := c.accounts[owner.String()]
	if account == nil || account.balance < req.Amount {
		return ton.StakingPrepared{}, ton.ErrStakingInsufficient
	}
	return c.preparedStakingLocked(ton.StakingDepositOp, ton.StakingActionDeposit, owner, req)
}

// PrepareUnstake validates a withdrawal and builds the unsigned pool
// transaction. It has no side effects; the action (immediate vs queued) is
// computed from the pool's current liquidity and applied on submit.
func (c *Chain) PrepareUnstake(_ context.Context, req ton.StakingRequest) (ton.StakingPrepared, error) {
	owner, err := ton.ParseAddress(req.Owner)
	if err != nil || req.Amount <= 0 {
		return ton.StakingPrepared{}, ton.ErrStakingInputInvalid
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.staking == nil || c.staking.address == "" {
		return ton.StakingPrepared{}, ton.ErrStakingDisabled
	}
	if c.staking.stakers[owner.String()] < req.Amount {
		return ton.StakingPrepared{}, ton.ErrStakingInsufficient
	}
	action := ton.StakingActionWithdraw
	if pool := c.accounts[c.staking.address]; pool == nil || pool.balance < req.Amount {
		action = ton.StakingActionWithdrawPending
	}
	return c.preparedStakingLocked(ton.StakingWithdrawOp, action, owner, req)
}

func (c *Chain) preparedStakingLocked(op uint32, action ton.StakingAction, owner *address.Address, req ton.StakingRequest) (ton.StakingPrepared, error) {
	body, err := ton.BuildStakingBody(op, req.QueryID, owner, req.Amount)
	if err != nil {
		return ton.StakingPrepared{}, err
	}
	return ton.StakingPrepared{
		Destination: c.staking.address,
		Value:       req.Amount,
		Body:        body.ToBOC(),
		Action:      action,
	}, nil
}

// ApplyStaking applies one staking body as if the pool had received it (moving
// the attached value and updating the staking accounting). It is the public seam
// the offline tests use; a submitted message reaches the same accounting through
// SendExternal.
func (c *Chain) ApplyStaking(ownerAddress string, body *cell.Cell) (ton.StakingAction, error) {
	owner, err := ton.ParseAddress(ownerAddress)
	if err != nil {
		return "", ton.ErrStakingInputInvalid
	}
	msg, ok, err := ton.ParseStakingBody(body)
	if err != nil {
		return "", err
	}
	if !ok || msg.Owner == nil {
		return "", ton.ErrStakingInputInvalid
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.staking == nil || c.staking.address == "" {
		return "", ton.ErrStakingDisabled
	}
	switch msg.Op {
	case ton.StakingDepositOp:
		account := c.accounts[owner.String()]
		if account == nil || account.balance < msg.Amount {
			return "", ton.ErrStakingInsufficient
		}
		account.balance -= msg.Amount
		c.creditLocked(c.staking.address, msg.Amount)
		c.staking.stakers[owner.String()] += msg.Amount
		c.staking.totalStaked += msg.Amount
		return ton.StakingActionDeposit, nil
	case ton.StakingWithdrawOp:
		if c.staking.stakers[owner.String()] < msg.Amount {
			return "", ton.ErrStakingInsufficient
		}
		c.staking.stakers[owner.String()] -= msg.Amount
		c.staking.totalStaked -= msg.Amount
		pool := c.accounts[c.staking.address]
		if pool == nil || pool.balance < msg.Amount {
			c.staking.pending[owner.String()] += msg.Amount
			return ton.StakingActionWithdrawPending, nil
		}
		pool.balance -= msg.Amount
		c.creditLocked(owner.String(), msg.Amount)
		return ton.StakingActionWithdraw, nil
	}
	return "", ton.ErrStakingInputInvalid
}

// applyStakingAfterTransferLocked applies a staking body whose attached message
// value SendExternal has already moved sender->pool. It updates only the staking
// accounting (a withdrawal still pays the owner from the pool), so a submitted
// deposit is never debited twice. c.mu is held.
func (c *Chain) applyStakingAfterTransferLocked(ownerKey string, msg ton.StakingMessage) {
	switch msg.Op {
	case ton.StakingDepositOp:
		c.staking.stakers[ownerKey] += msg.Amount
		c.staking.totalStaked += msg.Amount
	case ton.StakingWithdrawOp:
		if c.staking.stakers[ownerKey] < msg.Amount {
			return
		}
		c.staking.stakers[ownerKey] -= msg.Amount
		c.staking.totalStaked -= msg.Amount
		pool := c.accounts[c.staking.address]
		if pool == nil || pool.balance < msg.Amount {
			c.staking.pending[ownerKey] += msg.Amount
			return
		}
		pool.balance -= msg.Amount
		c.creditLocked(ownerKey, msg.Amount)
	}
}

// creditLocked adds value to an address, creating it if needed. c.mu is held.
func (c *Chain) creditLocked(raw string, nanoton int64) {
	acc := c.accounts[raw]
	if acc == nil {
		acc = &account{}
		c.accounts[raw] = acc
	}
	acc.balance += nanoton
}

var (
	_ ton.StakingBackend    = (*Chain)(nil)
	_ ton.StakingConfigurer = (*Chain)(nil)
)
