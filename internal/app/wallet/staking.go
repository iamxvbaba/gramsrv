package wallet

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"time"

	"telesrv/internal/domain"
	"telesrv/internal/ton"
)

var (
	// ErrStakingDisabled reports that no staking-pool backend is configured.
	ErrStakingDisabled = errors.New("wallet staking is not configured")
	// ErrStakingInvalidRequest reports a malformed stake/unstake amount.
	ErrStakingInvalidRequest = errors.New("invalid staking request")
)

// stakingFeeHeadroomNanoton is withheld from a stake_all amount so the wallet
// keeps enough balance to pay the network fee.
const stakingFeeHeadroomNanoton = 50_000_000

// StakingLedger persists the staking movement records the client resolves by
// message hash. The wallet service keeps no money ledger of its own, so the
// store is injected like the other wallet stores.
type StakingLedger interface {
	RecordWalletChainTransaction(ctx context.Context, tx domain.WalletChainTransaction) error
}

// WithStaking attaches the Layer 236 staking-pool backend. Without it the
// staking family fails closed with STAKING_UNAVAILABLE.
func WithStaking(backend ton.StakingBackend) ServiceOption {
	return func(s *Service) {
		s.staking = backend
	}
}

// WithStakingLedger attaches the store that records staking movements.
func WithStakingLedger(ledger StakingLedger) ServiceOption {
	return func(s *Service) {
		s.stakingLedger = ledger
	}
}

// StakingEnabled reports whether a staking-pool contract is wired.
func (s *Service) StakingEnabled() bool {
	return s != nil && s.staking != nil && s.staking.StakingPoolAddress() != ""
}

// GetStakingInfo reports the pool's state for the caller's wallet.
func (s *Service) GetStakingInfo(ctx context.Context, userID int64) (ton.StakingInfo, error) {
	link, err := s.stakingWallet(ctx, userID)
	if err != nil {
		return ton.StakingInfo{}, err
	}
	info, err := s.staking.StakingInfo(ctx, link.Address)
	if err != nil {
		return ton.StakingInfo{}, err
	}
	info.FillProfitEstimates()
	return info, nil
}

// Stake builds the prepared deposit transaction for the caller's wallet. It
// validates the amount against the wallet's spendable balance; the mapping from
// stake_all to a concrete amount happens here.
func (s *Service) Stake(ctx context.Context, userID int64, stakeAll bool, amount int64) (ton.StakingPrepared, error) {
	link, err := s.stakingWallet(ctx, userID)
	if err != nil {
		return ton.StakingPrepared{}, err
	}
	balance, err := s.accountBalance(ctx, userID, link.Address)
	if err != nil {
		return ton.StakingPrepared{}, err
	}
	if stakeAll {
		// Reserve network-fee headroom so the wallet can still pay for the
		// transaction (a real transfer reserves amount + gas.MaxFeeNanoton).
		if balance <= stakingFeeHeadroomNanoton {
			return ton.StakingPrepared{}, ton.ErrStakingInsufficient
		}
		amount = balance - stakingFeeHeadroomNanoton
	}
	if amount <= 0 {
		return ton.StakingPrepared{}, ErrStakingInvalidRequest
	}
	if amount > balance {
		return ton.StakingPrepared{}, ton.ErrStakingInsufficient
	}
	prepared, err := s.staking.PrepareStake(ctx, ton.StakingRequest{Owner: link.Address, QueryID: s.stakingQueryID(), Amount: amount})
	if err != nil {
		return ton.StakingPrepared{}, err
	}
	s.recordStaking(ctx, userID, prepared, amount)
	return prepared, nil
}

// Unstake builds the prepared withdrawal transaction for the caller's wallet.
// withdraw_all resolves to the owner's current stake, which requires a pool
// reader; an explicit amount is validated against the stake by the backend.
func (s *Service) Unstake(ctx context.Context, userID int64, withdrawAll bool, amount int64) (ton.StakingPrepared, error) {
	link, err := s.stakingWallet(ctx, userID)
	if err != nil {
		return ton.StakingPrepared{}, err
	}
	if withdrawAll {
		info, err := s.staking.StakingInfo(ctx, link.Address)
		if err != nil {
			return ton.StakingPrepared{}, err
		}
		amount = info.Staked
	}
	if amount <= 0 {
		return ton.StakingPrepared{}, ErrStakingInvalidRequest
	}
	prepared, err := s.staking.PrepareUnstake(ctx, ton.StakingRequest{Owner: link.Address, QueryID: s.stakingQueryID(), Amount: amount})
	if err != nil {
		return ton.StakingPrepared{}, err
	}
	s.recordStaking(ctx, userID, prepared, amount)
	return prepared, nil
}

// stakingWallet resolves the caller's wallet and requires it to be
// server-custodied: staking is only offered for a wallet telesrv can sign for
// (an imported wallet has no server-held key).
func (s *Service) stakingWallet(ctx context.Context, userID int64) (domain.WalletLink, error) {
	if !s.StakingEnabled() {
		return domain.WalletLink{}, ErrStakingDisabled
	}
	if userID <= 0 {
		return domain.WalletLink{}, domain.ErrWalletProofInvalid
	}
	links, err := s.store.WalletLinks(ctx, []int64{userID})
	if err != nil {
		return domain.WalletLink{}, err
	}
	if len(links) == 0 {
		return domain.WalletLink{}, domain.ErrWalletProofInvalid
	}
	key, found, err := s.store.WalletKey(ctx, userID)
	if err != nil {
		return domain.WalletLink{}, err
	}
	if !found || key == nil {
		return domain.WalletLink{}, ErrChainKeyMissing
	}
	return links[0], nil
}

// recordStaking stores the movement so getTransactionsByMsgHash can resolve it
// by the body hash the client already holds. A record failure must not fail the
// prepare: the client already has the transaction to sign.
func (s *Service) recordStaking(ctx context.Context, userID int64, prepared ton.StakingPrepared, amount int64) {
	if s.stakingLedger == nil {
		return
	}
	hash := sha256.Sum256(prepared.Body)
	amountNanoton := amount
	// Only an executed withdrawal credits the wallet; a queued withdrawal has
	// moved nothing yet, and a deposit leaves the wallet.
	incoming := prepared.Action == ton.StakingActionWithdraw
	switch prepared.Action {
	case ton.StakingActionDeposit:
		amountNanoton = -amount
	case ton.StakingActionWithdrawPending:
		amountNanoton = 0
	}
	_ = s.stakingLedger.RecordWalletChainTransaction(ctx, domain.WalletChainTransaction{
		UserID:        userID,
		RandomID:      s.stakingRandomID(),
		MsgHash:       base64.StdEncoding.EncodeToString(hash[:]),
		PeerAddress:   prepared.Destination,
		AmountNanoton: amountNanoton,
		Incoming:      incoming,
		StakingAction: string(prepared.Action),
		Date:          int(s.now().Unix()),
	})
}

// stakingRandomID returns a non-zero positive id so a staking ledger row can be
// addressed by wallet.getTransactionsByIDs and deduped by the random_id unique
// index (a zero id is not indexed).
func (s *Service) stakingRandomID() int64 {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		id := time.Now().UnixNano() & (1<<62 - 1)
		if id == 0 {
			return 1
		}
		return id
	}
	id := int64(binary.BigEndian.Uint64(raw[:]) >> 1)
	if id == 0 {
		id = 1
	}
	return id
}

// stakingQueryID returns a per-request id the pool attributes the action to.
func (s *Service) stakingQueryID() uint64 {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return uint64(time.Now().UnixNano())
	}
	return binary.BigEndian.Uint64(raw[:])
}
