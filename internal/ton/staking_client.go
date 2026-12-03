package ton

import (
	"context"
	"fmt"
	"math/big"
	"strings"
)

// SetStakingPoolAddress overrides the staking-pool contract on a live client. An
// invalid address is ignored (staking stays disabled), mirroring the offline
// simulator.
func (c *Client) SetStakingPoolAddress(raw string) {
	if c == nil {
		return
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		c.cfg.StakingPoolAddress = ""
		return
	}
	addr, err := ParseAddress(trimmed)
	if err != nil {
		c.cfg.StakingPoolAddress = ""
		return
	}
	c.cfg.StakingPoolAddress = addr.String()
}

// StakingPoolAddress reports the configured staking-pool contract, if any.
func (c *Client) StakingPoolAddress() string {
	if c == nil {
		return ""
	}
	return c.cfg.StakingPoolAddress
}

// StakingInfoGetMethod is the pool get-method that reports per-owner staking
// state as a tuple of integers:
//
//	(halted, deposits_closed, apr_basis_points, staked, available, pending_ton, round_closes_at)
//
// It is telesrv's own pool ABI, the read counterpart of the STKD/STKW bodies. A
// pool that does not implement it (or returns a different shape) reports the
// read as unavailable rather than inventing a figure.
const StakingInfoGetMethod = "get_staking_info"

// StakingInfo reads the configured pool's staking state for the owner through
// StakingInfoGetMethod.
func (c *Client) StakingInfo(ctx context.Context, owner string) (StakingInfo, error) {
	if c == nil || c.cfg.StakingPoolAddress == "" {
		return StakingInfo{}, ErrStakingDisabled
	}
	ownerAddr, err := ParseAddress(owner)
	if err != nil {
		return StakingInfo{}, ErrStakingInputInvalid
	}
	poolAddr, err := ParseAddress(c.cfg.StakingPoolAddress)
	if err != nil {
		return StakingInfo{}, ErrStakingDisabled
	}
	api, err := c.connect(ctx)
	if err != nil {
		return StakingInfo{}, err
	}
	callCtx, cancel := context.WithTimeout(ctx, c.cfg.RequestTimeout)
	defer cancel()
	block, err := api.CurrentMasterchainInfo(callCtx)
	if err != nil {
		return StakingInfo{}, fmt.Errorf("%w: masterchain info: %v", ErrUnavailable, err)
	}
	res, err := api.RunGetMethod(callCtx, block, poolAddr, StakingInfoGetMethod, ownerAddr)
	if err != nil {
		return StakingInfo{}, fmt.Errorf("%w: staking get-method: %v", ErrUnavailable, err)
	}
	return parseStakingInfoTuple(res.AsTuple())
}

// parseStakingInfoTuple maps the StakingInfoGetMethod stack into StakingInfo.
func parseStakingInfoTuple(tuple []any) (StakingInfo, error) {
	if len(tuple) < 7 {
		return StakingInfo{}, fmt.Errorf("%w: staking get-method returned %d values, want 7", ErrUnavailable, len(tuple))
	}
	values := make([]int64, 7)
	for i := range values {
		n, ok := tuple[i].(*big.Int)
		if !ok || n == nil || !n.IsInt64() {
			return StakingInfo{}, fmt.Errorf("%w: staking get-method value %d is not an integer", ErrUnavailable, i)
		}
		values[i] = n.Int64()
	}
	if values[3] < 0 || values[4] < 0 || values[5] < 0 {
		return StakingInfo{}, fmt.Errorf("%w: staking get-method returned a negative balance", ErrUnavailable)
	}
	return StakingInfo{
		Halted:         values[0] != 0,
		DepositsClosed: values[1] != 0,
		Apr:            float64(values[2]) / 10_000,
		Staked:         values[3],
		Available:      values[4],
		PendingTon:     values[5],
		RoundClosesAt:  int(values[6]),
	}, nil
}

// PrepareStake builds the unsigned deposit for the configured pool. It needs no
// chain read: the body is a pure function of the request and the pool address.
func (c *Client) PrepareStake(_ context.Context, req StakingRequest) (StakingPrepared, error) {
	return c.prepareStaking(StakingDepositOp, StakingActionDeposit, req)
}

// PrepareUnstake builds the unsigned withdrawal for the configured pool.
func (c *Client) PrepareUnstake(_ context.Context, req StakingRequest) (StakingPrepared, error) {
	return c.prepareStaking(StakingWithdrawOp, StakingActionWithdraw, req)
}

func (c *Client) prepareStaking(op uint32, action StakingAction, req StakingRequest) (StakingPrepared, error) {
	if c == nil || c.cfg.StakingPoolAddress == "" {
		return StakingPrepared{}, ErrStakingDisabled
	}
	owner, err := ParseAddress(req.Owner)
	if err != nil {
		return StakingPrepared{}, ErrStakingInputInvalid
	}
	body, err := BuildStakingBody(op, req.QueryID, owner, req.Amount)
	if err != nil {
		return StakingPrepared{}, err
	}
	return StakingPrepared{
		Destination: c.cfg.StakingPoolAddress,
		Value:       req.Amount,
		Body:        body.ToBOC(),
		Action:      action,
	}, nil
}

var (
	_ StakingBackend    = (*Client)(nil)
	_ StakingConfigurer = (*Client)(nil)
)
