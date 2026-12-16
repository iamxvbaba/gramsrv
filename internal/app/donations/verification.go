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
	// New deposits store the transaction-local ordinal of the token Transfer
	// log, which survives a reorg that re-includes the same transaction in a
	// block with different preceding logs. Legacy rows stored the block-wide log
	// index, so accept either that index or the stable ordinal; if neither
	// matches, a single content-matching transfer is the legacy fallback.
	ordinals := make(map[*types.Log]int)
	ordinal := 0
	for _, lg := range receipt.Logs {
		if lg == nil || lg.Removed || len(lg.Topics) == 0 || lg.Topics[0] != erc20TransferSig {
			continue
		}
		if lg.Address == configuredContract {
			ordinals[lg] = ordinal
			ordinal++
		}
	}
	var candidates []*types.Log
	for _, lg := range receipt.Logs {
		if lg == nil || lg.Removed || len(lg.Topics) != 3 || lg.Topics[0] != erc20TransferSig || len(lg.Data) != 32 {
			continue
		}
		if lg.Topics[2] != common.BytesToHash(to.Bytes()) {
			continue
		}
		if new(big.Int).SetBytes(lg.Data).Cmp(amount) != 0 {
			return depositVerificationInvalid, -1, nil
		}
		matchIndex := int(lg.Index) == d.LogIndex
		if ord, ok := ordinals[lg]; ok && ord == d.LogIndex {
			matchIndex = true
		}
		if matchIndex {
			if lg.Address != configuredContract {
				// The exact transfer is present but under a different token contract:
				// the operator changed the token contract address (or the configured
				// address is stale), so defer instead of orphaning a valid deposit.
				return depositVerificationConfigDrift, -1, nil
			}
			return depositVerificationValid, canonicalBlock, nil
		}
		candidates = append(candidates, lg)
	}
	if len(candidates) == 1 {
		if candidates[0].Address != configuredContract {
			return depositVerificationConfigDrift, -1, nil
		}
		return depositVerificationValid, canonicalBlock, nil
	}
	return depositVerificationInvalid, -1, nil
}
