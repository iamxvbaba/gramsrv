package donations

import (
	"context"
	"errors"
	"math/big"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"telesrv/internal/domain"
)

type depositChainReader interface {
	TransactionReceipt(context.Context, common.Hash) (*types.Receipt, error)
	TransactionByHash(context.Context, common.Hash) (*types.Transaction, bool, error)
	HeaderByNumber(context.Context, *big.Int) (*types.Header, error)
}

// depositVerificationStatus separates an explicit canonical-chain rejection
// from a transient RPC miss (ethereum.NotFound while a load-balanced node is
// behind) so the watcher never permanently orphans a valid deposit on a
// lagging node response.
type depositVerificationStatus int

const (
	depositVerificationValid depositVerificationStatus = iota
	depositVerificationInvalid
	depositVerificationMissing
	// depositVerificationConfigDrift means the token registry or the tracked
	// token contract no longer matches what this deposit was recorded from.
	// That is operator configuration drift, never proof of a reorg, so the
	// watcher defers without orphaning.
	depositVerificationConfigDrift
)

// Verify the transfer immediately before ledger credit. Confirmation counts
// alone do not establish success or canonical-chain membership after a reorg.
func verifyDeposit(ctx context.Context, client depositChainReader, d domain.DonationDeposit, address string, token domain.DonationToken, latest uint64, depth int) (bool, error) {
	if d.BlockNumber < 0 || depth <= 0 {
		return false, nil
	}
	status, canonicalBlock, err := verifyDepositCanonicalStatus(ctx, client, d, address, token)
	if err != nil || status != depositVerificationValid {
		return false, err
	}
	// Depth is measured at the block that currently contains the canonical
	// receipt, not at the originally observed height: a shallow reorg can
	// re-include the same transaction at a different height.
	if canonicalBlock < 0 || uint64(canonicalBlock) > latest || latest-uint64(canonicalBlock)+1 < uint64(depth) {
		return false, nil
	}
	return true, nil
}

// verifyDepositCanonical checks receipt/header/transfer facts without the
// confirmation-depth gate, returning false only for explicit proof that the
// transfer is not canonical.
func verifyDepositCanonical(ctx context.Context, client depositChainReader, d domain.DonationDeposit, address string, token domain.DonationToken) (bool, error) {
	status, _, err := verifyDepositCanonicalStatus(ctx, client, d, address, token)
	return status == depositVerificationValid, err
}

// verifyDepositCanonicalStatus checks receipt/header/transfer facts without the
// confirmation-depth gate and returns the canonical block containing the
// receipt. A NotFound lookup is depositVerificationMissing (bounded by the
// watcher's missing-deposit grace window); missing/unwatchable token
// configuration or a changed tracked contract is
// depositVerificationConfigDrift; structural mismatches are explicit invalid
// evidence and may be orphaned.
func verifyDepositCanonicalStatus(ctx context.Context, client depositChainReader, d domain.DonationDeposit, address string, token domain.DonationToken) (depositVerificationStatus, int64, error) {
	if d.BlockNumber < 0 || !common.IsHexAddress(address) {
		return depositVerificationInvalid, -1, nil
	}
	hash := common.HexToHash(d.TxHash)
	receipt, err := client.TransactionReceipt(ctx, hash)
	if errors.Is(err, ethereum.NotFound) {
		return depositVerificationMissing, -1, nil
	}
	if err != nil {
		return depositVerificationInvalid, -1, err
	}
	if receipt == nil || receipt.Status != types.ReceiptStatusSuccessful || receipt.TxHash != hash || receipt.BlockNumber == nil ||
		receipt.BlockNumber.Sign() < 0 || !receipt.BlockNumber.IsInt64() {
		return depositVerificationInvalid, -1, nil
	}
	header, err := client.HeaderByNumber(ctx, receipt.BlockNumber)
	if errors.Is(err, ethereum.NotFound) {
		return depositVerificationMissing, -1, nil
	}
	if err != nil {
		return depositVerificationInvalid, -1, err
	}
	if header == nil || header.Hash() != receipt.BlockHash {
		return depositVerificationInvalid, -1, nil
	}
	canonicalBlock := receipt.BlockNumber.Int64()
	amount, ok := new(big.Int).SetString(d.AmountRaw, 10)
	if !ok || amount.Sign() <= 0 {
		return depositVerificationInvalid, -1, nil
	}
	to := common.HexToAddress(address)
	if d.TokenSymbol == "" {
		tx, pending, err := client.TransactionByHash(ctx, hash)
		if errors.Is(err, ethereum.NotFound) {
			return depositVerificationMissing, -1, nil
		}
		if err != nil {
			return depositVerificationInvalid, -1, err
		}
		if tx != nil && !pending && tx.Hash() == hash && tx.To() != nil && *tx.To() == to && tx.Value().Cmp(amount) == 0 && d.LogIndex == -1 {
			return depositVerificationValid, canonicalBlock, nil
		}
		return depositVerificationInvalid, -1, nil
	}
	// A missing, renamed, or not-yet-configured token entry is operator
	// configuration drift, not proof that the on-chain deposit is invalid.
	if !token.Watchable() || token.Symbol != d.TokenSymbol || !common.IsHexAddress(token.ContractAddress) {
		return depositVerificationConfigDrift, -1, nil
	}
	configuredContract := common.HexToAddress(token.ContractAddress)
	toTopic := common.BytesToHash(to.Bytes())
	transferMatches := func(lg *types.Log) bool {
		return lg != nil && !lg.Removed && len(lg.Topics) == 3 && lg.Topics[0] == erc20TransferSig &&
			len(lg.Data) == 32 && lg.Topics[2] == toTopic && new(big.Int).SetBytes(lg.Data).Cmp(amount) == 0
	}
	// New deposits store the transaction-local ordinal of the token Transfer
	// log, which survives a reorg that re-includes the same transaction in a
	// block with different preceding logs. Assign ordinals exactly as
	// scanTokenTransfers does: over complete Transfer logs for this token
	// contract, in block log order.
	ordinals := make(map[*types.Log]int)
	ordinal := 0
	for _, lg := range receipt.Logs {
		if lg == nil || lg.Removed || len(lg.Topics) < 3 || len(lg.Data) == 0 || lg.Topics[0] != erc20TransferSig {
			continue
		}
		if lg.Address == configuredContract {
			ordinals[lg] = ordinal
			ordinal++
		}
	}
	// Prefer the stable token-local ordinal. Only fall back to legacy block-wide
	// log indexes or content matching when no row was recorded with that ordinal.
	var ordinalMatch, blockIndexMatch *types.Log
	for _, lg := range receipt.Logs {
		if ord, ok := ordinals[lg]; ok && ord == d.LogIndex {
			ordinalMatch = lg
			break
		}
	}
	if ordinalMatch != nil && transferMatches(ordinalMatch) {
		return depositVerificationValid, canonicalBlock, nil
	}
	// An ordinal collision can still belong to a legacy row recorded with its
	// block-wide log index; try the legacy identity before declaring invalid.
	for _, lg := range receipt.Logs {
		if lg == nil || lg.Removed || int(lg.Index) != d.LogIndex {
			continue
		}
		blockIndexMatch = lg
		break
	}
	if blockIndexMatch != nil {
		if blockIndexMatch.Address != configuredContract {
			if transferMatches(blockIndexMatch) {
				// The exact transfer moved under a different token contract:
				// the operator likely changed the contract address, so defer
				// instead of orphaning a valid deposit.
				return depositVerificationConfigDrift, -1, nil
			}
			return depositVerificationInvalid, -1, nil
		}
		if transferMatches(blockIndexMatch) {
			return depositVerificationValid, canonicalBlock, nil
		}
		return depositVerificationInvalid, -1, nil
	}
	// Legacy rows whose stored block index changed after a reorg fall back to a
	// unique content-matching transfer of this configured token.
	var configuredMatches, otherMatches []*types.Log
	for _, lg := range receipt.Logs {
		if !transferMatches(lg) {
			continue
		}
		if lg.Address == configuredContract {
			configuredMatches = append(configuredMatches, lg)
		} else {
			otherMatches = append(otherMatches, lg)
		}
	}
	if len(configuredMatches) == 1 {
		return depositVerificationValid, canonicalBlock, nil
	}
	if len(configuredMatches) == 0 && len(otherMatches) == 1 {
		return depositVerificationConfigDrift, -1, nil
	}
	return depositVerificationInvalid, -1, nil
}
