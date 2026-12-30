package rpc

import (
	"context"
	"errors"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"github.com/iamxvbaba/td/tlprofile"

	walletapp "telesrv/internal/app/wallet"
	"telesrv/internal/domain"
	"telesrv/internal/ton"
)

// WalletStakingService is implemented by app/wallet when a Layer 236
// staking-pool backend is configured. It is a separate optional interface (like
// WalletOnChainService) so a wallet without staking keeps answering
// STAKING_UNAVAILABLE instead of advertising a capability it does not have.
type WalletStakingService interface {
	StakingEnabled() bool
	GetStakingInfo(ctx context.Context, userID int64) (ton.StakingInfo, error)
	Stake(ctx context.Context, userID int64, stakeAll bool, amount int64) (ton.StakingPrepared, error)
	Unstake(ctx context.Context, userID int64, withdrawAll bool, amount int64) (ton.StakingPrepared, error)
}

// registerWalletStaking maps the Layer 236 wallet staking family to the wallet
// service. It is called from registerLayer236, replacing the previous
// fail-closed stubs.
func (r *Router) registerWalletStaking(d *tlprofile.Dispatcher) {
	registerRPC[*tg.WalletGetStakingInfoRequest](d, tlprofile.SemanticMethodWalletGetStakingInfo, func(ctx context.Context, _ *tg.WalletGetStakingInfoRequest) (any, error) {
		return r.onWalletGetStakingInfo(ctx)
	})
	registerRPC[*tg.WalletStakeRequest](d, tlprofile.SemanticMethodWalletStake, func(ctx context.Context, req *tg.WalletStakeRequest) (any, error) {
		return r.onWalletStake(ctx, req)
	})
	registerRPC[*tg.WalletUnstakeRequest](d, tlprofile.SemanticMethodWalletUnstake, func(ctx context.Context, req *tg.WalletUnstakeRequest) (any, error) {
		return r.onWalletUnstake(ctx, req)
	})
}

// stakingUnavailableErr is the scoped error an unconfigured deployment (no TON,
// or no staking pool) returns for the whole staking family.
func stakingUnavailableErr() error {
	return tgerr.New(400, "STAKING_UNAVAILABLE")
}

// walletStakingCaller authenticates, rate-limits and resolves the configured
// staking backend.
func (r *Router) walletStakingCaller(ctx context.Context, scope string) (int64, WalletStakingService, error) {
	uid, _, err := r.walletCaller(ctx, scope, 60)
	if err != nil {
		return 0, nil, err
	}
	staking, ok := r.deps.Wallet.(WalletStakingService)
	if !ok || !staking.StakingEnabled() {
		return 0, nil, stakingUnavailableErr()
	}
	return uid, staking, nil
}

func (r *Router) onWalletGetStakingInfo(ctx context.Context) (any, error) {
	uid, staking, err := r.walletStakingCaller(ctx, "staking-info")
	if err != nil {
		return nil, err
	}
	info, err := staking.GetStakingInfo(ctx, uid)
	if err != nil {
		return nil, stakingRPCError(err)
	}
	return stakingInfoToTL(info), nil
}

func (r *Router) onWalletStake(ctx context.Context, req *tg.WalletStakeRequest) (any, error) {
	if req == nil || req.Flags&^0x1 != 0 {
		return nil, inputRequestInvalidErr()
	}
	stakeAll := req.GetStakeAll()
	if !stakeAll && req.Amount <= 0 {
		return nil, inputRequestInvalidErr()
	}
	uid, staking, err := r.walletStakingCaller(ctx, "stake")
	if err != nil {
		return nil, err
	}
	prepared, err := staking.Stake(ctx, uid, stakeAll, req.Amount)
	if err != nil {
		return nil, stakingRPCError(err)
	}
	return stakingPreparedToTL(prepared), nil
}

func (r *Router) onWalletUnstake(ctx context.Context, req *tg.WalletUnstakeRequest) (any, error) {
	if req == nil || req.Flags&^0x1 != 0 {
		return nil, inputRequestInvalidErr()
	}
	withdrawAll := req.GetWithdrawAll()
	if !withdrawAll && req.Amount <= 0 {
		return nil, inputRequestInvalidErr()
	}
	uid, staking, err := r.walletStakingCaller(ctx, "unstake")
	if err != nil {
		return nil, err
	}
	prepared, err := staking.Unstake(ctx, uid, withdrawAll, req.Amount)
	if err != nil {
		return nil, stakingRPCError(err)
	}
	return stakingPreparedToTL(prepared), nil
}

func stakingInfoToTL(info ton.StakingInfo) *tg.WalletStakingInfo {
	out := &tg.WalletStakingInfo{
		Halted:         info.Halted,
		DepositsClosed: info.DepositsClosed,
		Apr:            info.Apr,
		Staked:         info.Staked,
		Available:      info.Available,
		PendingTon:     info.PendingTon,
		RoundClosesAt:  info.RoundClosesAt,
	}
	if info.DailyProfit > 0 {
		out.SetDailyProfit(info.DailyProfit)
	}
	if info.MonthlyProfit > 0 {
		out.SetMonthlyProfit(info.MonthlyProfit)
	}
	if info.EarnedTotal > 0 {
		out.SetEarnedTotal(info.EarnedTotal)
	}
	return out
}

func stakingPreparedToTL(prepared ton.StakingPrepared) *tg.WalletStakingPrepared {
	return &tg.WalletStakingPrepared{
		Destination: prepared.Destination,
		Value:       prepared.Value,
		Body:        prepared.Body,
	}
}

// stakingRPCError maps the wallet/ton staking errors to the client-facing TL
// errors. An unconfigured pool and an un-signable wallet are both "this
// capability is not available here", not internal failures.
func stakingRPCError(err error) error {
	switch {
	case errors.Is(err, walletapp.ErrStakingDisabled),
		errors.Is(err, ton.ErrStakingDisabled),
		errors.Is(err, walletapp.ErrChainDisabled),
		errors.Is(err, walletapp.ErrChainKeyMissing),
		errors.Is(err, walletapp.ErrWalletCreationDisabled),
		errors.Is(err, ton.ErrStakingHalted),
		errors.Is(err, ton.ErrStakingDepositsClosed):
		return stakingUnavailableErr()
	case errors.Is(err, ton.ErrStakingInsufficient):
		return balanceTooLowErr()
	case errors.Is(err, walletapp.ErrStakingInvalidRequest), errors.Is(err, ton.ErrStakingInputInvalid):
		return inputRequestInvalidErr()
	case errors.Is(err, domain.ErrWalletProofInvalid):
		return tgerr.New(400, "WALLET_PROOF_INVALID")
	case errors.Is(err, ton.ErrUnavailable), errors.Is(err, walletapp.ErrProviderUnavailable):
		return tgerr.New(503, "WALLET_PROVIDER_UNAVAILABLE")
	}
	return internalErr()
}
