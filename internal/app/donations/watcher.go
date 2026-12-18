package donations

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"go.uber.org/zap"

	"telesrv/internal/domain"
)

// erc20TransferSig is keccak256("Transfer(address,address,uint256)"), the
// standard ERC-20 Transfer event topic0 every USDT/USDC deposit is found by.
var erc20TransferSig = common.HexToHash("0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef")

// maxScanBatchBlocks caps how many blocks one pass advances by, so a
// watcher that's behind (first run, or recovering after downtime) catches
// up in bounded steps rather than one huge eth_getLogs/BlockByNumber burst.
const maxScanBatchBlocks = 2000

// missingDepositOrphanTTL bounds how long a recorded deposit whose receipt or
// transaction is permanently missing (ethereum.NotFound, e.g. a dropped tx or
// a reorg that never re-included it) may stay pending/confirmed. The watcher
// cursor has already advanced past the original block, so without this TTL a
// vanished deposit would be retried forever.
const missingDepositOrphanTTL = 24 * time.Hour

// WatchChain runs the watcher for one enabled, watchable chain until ctx is
// canceled: poll for new blocks, record deposits to known user addresses
// (native transfers by scanning block transactions, ERC-20 transfers via
// eth_getLogs), advance every pending deposit's confirmation count, and
// credit Stars for anything that reaches the chain's confirmation depth.
// Call it in its own goroutine per chain -- it blocks until ctx is done or
// an unrecoverable setup error occurs.
func (s *Service) WatchChain(ctx context.Context, chainKey string, pollInterval time.Duration, log *zap.Logger) error {
	if s == nil || s.store == nil {
		return domain.ErrDonationWalletNotConfigured
	}
	chain, found, err := s.store.DonationChain(ctx, chainKey)
	if err != nil {
		return err
	}
	if !found {
		return domain.ErrDonationChainNotFound
	}
	if !chain.Watchable() {
		return domain.ErrDonationChainDisabled
	}
	tokens, err := s.store.DonationTokens(ctx, chainKey)
	if err != nil {
		return err
	}
	watchedTokens := make([]domain.DonationToken, 0, len(tokens))
	for _, t := range tokens {
		if t.Watchable() {
			watchedTokens = append(watchedTokens, t)
		}
	}
	client, err := ethclient.DialContext(ctx, chain.RPCURL)
	if err != nil {
		return fmt.Errorf("donations: dial %s: %w", chain.Key, err)
	}
	defer client.Close()
	networkID, err := client.ChainID(ctx)
	if err != nil {
		return fmt.Errorf("read donation chain ID: %w", err)
	}
	if networkID.Cmp(big.NewInt(chain.ChainID)) != 0 {
		return fmt.Errorf("donation chain ID mismatch")
	}

	if pollInterval <= 0 {
		pollInterval = 5 * time.Second
	}
	if log == nil {
		log = zap.NewNop()
	}
	log = log.With(zap.String("donation_chain", chain.Key))
	log.Info("donation watcher started", zap.Int64("chain_id", chain.ChainID), zap.Int("confirmations_required", chain.ConfirmationsRequired))

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		if err := s.scanOnce(ctx, client, chain, watchedTokens, log); err != nil && !errors.Is(err, context.Canceled) {
			log.Warn("donation scan pass failed", zap.Error(err))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (s *Service) scanOnce(ctx context.Context, client *ethclient.Client, chain domain.DonationChain, tokens []domain.DonationToken, log *zap.Logger) error {
	current, found, err := s.store.DonationChain(ctx, chain.Key)
	if err != nil {
		return err
	}
	if !found || !current.Watchable() {
		return domain.ErrDonationChainDisabled
	}
	if current.RPCURL != chain.RPCURL || current.ChainID != chain.ChainID {
		return fmt.Errorf("donation endpoint changed; restart watcher")
	}
	chain = current
	latest, err := client.BlockNumber(ctx)
	if err != nil {
		return fmt.Errorf("get latest block: %w", err)
	}
	cursor, err := s.store.DonationChainCursor(ctx, chain.Key)
	if err != nil {
		return err
	}
	from := uint64(cursor) + 1
	if cursor == 0 {
		// First run ever: don't replay the chain's entire history looking
		// for deposits to addresses that (mostly) didn't exist yet. Start
		// from the current tip.
		from = latest
	}
	to := latest
	if to < from {
		return s.refreshConfirmationsAndCredit(ctx, client, chain, latest, log)
	}
	if to-from > maxScanBatchBlocks {
		to = from + maxScanBatchBlocks
	}

	if err := s.scanNativeTransfers(ctx, client, chain, from, to, log); err != nil {
		return fmt.Errorf("scan native transfers: %w", err)
	}
	for _, token := range tokens {
		if err := s.scanTokenTransfers(ctx, client, chain, token, from, to, log); err != nil {
			return fmt.Errorf("scan %s transfers: %w", token.Symbol, err)
		}
	}
	if err := s.store.SetDonationChainCursor(ctx, chain.Key, int64(to)); err != nil {
		return err
	}
	return s.refreshConfirmationsAndCredit(ctx, client, chain, latest, log)
}

func (s *Service) scanNativeTransfers(ctx context.Context, client *ethclient.Client, chain domain.DonationChain, from, to uint64, log *zap.Logger) error {
	for bn := from; bn <= to; bn++ {
		block, err := client.BlockByNumber(ctx, new(big.Int).SetUint64(bn))
		if err != nil {
			return fmt.Errorf("fetch block %d: %w", bn, err)
		}
		for _, tx := range block.Transactions() {
			toAddr := tx.To()
			if toAddr == nil || tx.Value() == nil || tx.Value().Sign() <= 0 {
				continue // contract creation, or a zero-value call
			}
			userID, isOurs, err := s.store.DonationUserByAddress(ctx, normalizeAddress(toAddr.Hex()))
			if err != nil {
				return err
			}
			if !isOurs {
				continue
			}
			if err := s.recordDeposit(ctx, chain, userID, "", tx.Hash().Hex(), -1, int64(bn), tx.Value().String(), log); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) scanTokenTransfers(ctx context.Context, client *ethclient.Client, chain domain.DonationChain, token domain.DonationToken, from, to uint64, log *zap.Logger) error {
	logs, err := client.FilterLogs(ctx, ethereum.FilterQuery{
		FromBlock: new(big.Int).SetUint64(from),
		ToBlock:   new(big.Int).SetUint64(to),
		Addresses: []common.Address{common.HexToAddress(token.ContractAddress)},
		Topics:    [][]common.Hash{{erc20TransferSig}},
	})
	if err != nil {
		return fmt.Errorf("filter %s logs: %w", token.Symbol, err)
	}
	// Group by transaction and order by the block log index so the stored rank
	// is the transaction-local ordinal among the watched token's Transfer logs;
	// that ordinal is stable across a shallow reorg even when the block-wide log
	// index changes.
	byTx := make(map[string][]types.Log)
	for _, lg := range logs {
		if lg.Removed || len(lg.Topics) < 3 || len(lg.Data) == 0 {
			continue // Removed: a reorg already dropped this log; incomplete: not a standard Transfer.
		}
		key := strings.ToLower(lg.TxHash.Hex())
		byTx[key] = append(byTx[key], lg)
	}
	for _, group := range byTx {
		sort.SliceStable(group, func(i, j int) bool { return group[i].Index < group[j].Index })
		for ordinal, lg := range group {
			toAddr := common.HexToAddress(lg.Topics[2].Hex())
			userID, isOurs, err := s.store.DonationUserByAddress(ctx, normalizeAddress(toAddr.Hex()))
			if err != nil {
				return err
			}
			if !isOurs {
				continue
			}
			amount := new(big.Int).SetBytes(lg.Data)
			if amount.Sign() <= 0 {
				continue
			}
			if err := s.recordDeposit(ctx, chain, userID, token.Symbol, lg.TxHash.Hex(), ordinal, int64(lg.BlockNumber), amount.String(), log); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) recordDeposit(ctx context.Context, chain domain.DonationChain, userID int64, tokenSymbol, txHash string, logIndex int, blockNumber int64, amountRaw string, log *zap.Logger) error {
	deposit := domain.DonationDeposit{
		UserID: userID, ChainKey: chain.Key, TokenSymbol: tokenSymbol,
		TxHash: strings.ToLower(txHash), LogIndex: logIndex, BlockNumber: blockNumber,
		AmountRaw: amountRaw, Status: domain.DonationDepositPending,
	}
	recorded, created, err := s.store.RecordDonationDeposit(ctx, deposit)
	if err != nil {
		return err
	}
	if created {
		log.Info("donation deposit detected", zap.Int64("user_id", userID), zap.String("tx_hash", recorded.TxHash),
			zap.String("token", tokenSymbol), zap.String("amount_raw", amountRaw))
	}
	return nil
}

type donationDepositBlockUpdater interface {
	UpdateDonationDepositBlockNumber(ctx context.Context, depositID, blockNumber int64) (domain.DonationDeposit, error)
}

// refreshConfirmationsAndCredit advances every still-pending deposit's
// confirmation count against the latest known block height, then credits
// Stars for anything that has just reached (or previously reached, e.g.
// after a restart) the chain's required depth.
func (s *Service) refreshConfirmationsAndCredit(ctx context.Context, client depositChainReader, chain domain.DonationChain, latest uint64, log *zap.Logger) error {
	tokensByChain, err := s.store.DonationTokens(ctx, chain.Key)
	if err != nil {
		return err
	}
	tokenBySymbol := make(map[string]domain.DonationToken, len(tokensByChain))
	for _, t := range tokensByChain {
		tokenBySymbol[t.Symbol] = t
	}
	orphanDeposit := func(d domain.DonationDeposit) error {
		orphaned, err := s.store.OrphanDonationDeposit(ctx, d.ID)
		if err != nil {
			return err
		}
		if orphaned {
			log.Warn("donation deposit orphaned after reorg", zap.Int64("deposit_id", d.ID), zap.String("tx_hash", d.TxHash))
		}
		return nil
	}
	ignoreDeposit := func(d domain.DonationDeposit, reason string) error {
		ignored, err := s.store.IgnoreDonationDeposit(ctx, d.ID)
		if err != nil {
			return err
		}
		if ignored {
			log.Warn("donation deposit ignored as permanently uncreditable",
				zap.Int64("deposit_id", d.ID), zap.String("tx_hash", d.TxHash), zap.String("reason", reason))
		}
		return nil
	}
	applyCanonicalBlock := func(d *domain.DonationDeposit, canonicalBlock int64) error {
		if d == nil || canonicalBlock < 0 || canonicalBlock == d.BlockNumber {
			return nil
		}
		if updater, ok := s.store.(donationDepositBlockUpdater); ok {
			updated, err := updater.UpdateDonationDepositBlockNumber(ctx, d.ID, canonicalBlock)
			if err != nil {
				return err
			}
			if updated.ID != 0 {
				d.BlockNumber = updated.BlockNumber
				return nil
			}
		}
		d.BlockNumber = canonicalBlock
		return nil
	}
	now := time.Now()
	missingExpired := func(d domain.DonationDeposit) bool {
		return !d.DetectedAt.IsZero() && now.Sub(d.DetectedAt) >= missingDepositOrphanTTL
	}
	pending, err := s.store.PendingDonationDeposits(ctx, chain.Key)
	if err != nil {
		return err
	}
	for _, d := range pending {
		if d.BlockNumber < 0 || d.BlockNumber > int64(latest) {
			continue // a log/tx from a block this pass hasn't fully confirmed as latest yet
		}
		address, found, err := s.store.DonationAddressForUser(ctx, d.UserID)
		if err != nil {
			return err
		}
		if !found {
			log.Warn("donation deposit skipped: user has no assigned address", zap.Int64("deposit_id", d.ID), zap.Int64("user_id", d.UserID))
			continue
		}
		status, canonicalBlock, err := verifyDepositCanonicalStatus(ctx, client, d, address.Address, tokenBySymbol[d.TokenSymbol])
		if err != nil {
			return err
		}
		switch status {
		case depositVerificationMissing:
			// NotFound is transient, never proof of a reorg; only a deposit
			// missing past the grace window is eventually orphaned.
			if missingExpired(d) {
				if err := orphanDeposit(d); err != nil {
					return err
				}
			}
			continue
		case depositVerificationConfigDrift:
			// Operator configuration drift (missing token row or changed token
			// contract) must never orphan an otherwise valid deposit.
			continue
		case depositVerificationInvalid:
			if err := orphanDeposit(d); err != nil {
				return err
			}
			continue
		}
		if err := applyCanonicalBlock(&d, canonicalBlock); err != nil {
			return err
		}
		if d.BlockNumber < 0 || uint64(d.BlockNumber) > latest {
			continue
		}
		confirmations := int(int64(latest) - d.BlockNumber + 1)
		if _, err := s.store.UpdateDonationDepositConfirmations(ctx, chain.Key, d.TxHash, d.TokenSymbol, d.LogIndex, confirmations); err != nil {
			return err
		}
	}

	confirmedPager, hasPager := s.store.(interface {
		ConfirmedUncreditedDepositsAfter(ctx context.Context, chainKey string, afterID int64, limit int) ([]domain.DonationDeposit, error)
	})
	afterID := int64(0)
	for {
		var (
			confirmed []domain.DonationDeposit
			err       error
		)
		if hasPager {
			confirmed, err = confirmedPager.ConfirmedUncreditedDepositsAfter(ctx, chain.Key, afterID, 100)
		} else {
			if afterID > 0 {
				return nil
			}
			confirmed, err = s.store.ConfirmedUncreditedDeposits(ctx, chain.Key, 100)
		}
		if err != nil {
			return err
		}
		if len(confirmed) == 0 {
			return nil
		}
		for _, d := range confirmed {
			decimals := chain.NativeDecimals
			if d.TokenSymbol != "" {
				decimals = tokenBySymbol[d.TokenSymbol].Decimals
			}
			address, found, err := s.store.DonationAddressForUser(ctx, d.UserID)
			if err != nil {
				return err
			}
			if !found {
				log.Warn("donation deposit skipped: user has no assigned address", zap.Int64("deposit_id", d.ID), zap.Int64("user_id", d.UserID))
				continue
			}
			status, canonicalBlock, err := verifyDepositCanonicalStatus(ctx, client, d, address.Address, tokenBySymbol[d.TokenSymbol])
			if err != nil {
				return err
			}
			switch status {
			case depositVerificationMissing:
				if missingExpired(d) {
					if err := orphanDeposit(d); err != nil {
						return err
					}
				}
				continue
			case depositVerificationConfigDrift:
				continue
			case depositVerificationInvalid:
				if err := orphanDeposit(d); err != nil {
					return err
				}
				continue
			}
			if err := applyCanonicalBlock(&d, canonicalBlock); err != nil {
				return err
			}
			// Confirmation-depth failures (including an operator raising the
			// required depth, a lagging RPC returning a lower head, or a shallow
			// reorg moving the tx to a newer block) must defer, never orphan.
			if d.BlockNumber < 0 || chain.ConfirmationsRequired <= 0 ||
				uint64(d.BlockNumber) > latest ||
				latest-uint64(d.BlockNumber)+1 < uint64(chain.ConfirmationsRequired) {
				continue
			}
			amount, ok := new(big.Int).SetString(d.AmountRaw, 10)
			if !ok {
				log.Error("donation deposit has unparseable amount, ignoring credit", zap.Int64("deposit_id", d.ID), zap.String("amount_raw", d.AmountRaw))
				if err := ignoreDeposit(d, "unparseable amount"); err != nil {
					return err
				}
				continue
			}
			// Stablecoins are pegged 1:1 to USD; native currency uses the
			// chain's manual admin-set rate until a Chainlink feed is wired in
			// (see domain.DonationChain.PriceFeedAddress).
			rateMicros := int64(microsPerWhole)
			if d.TokenSymbol == "" {
				rateMicros = chain.ManualUSDRateMicros
			}
			usdMicros := usdMicrosForAmount(amount, decimals, rateMicros)
			stars := starsForUSDMicros(usdMicros)
			if stars <= 0 {
				log.Warn("donation deposit priced to zero stars, ignoring credit", zap.Int64("deposit_id", d.ID), zap.Int64("usd_micros", usdMicros))
				if err := ignoreDeposit(d, "zero stars"); err != nil {
					return err
				}
				continue
			}
			credited, ok, err := s.store.CreditDonationDeposit(ctx, d.ID, usdMicros, stars, int(time.Now().Unix()))
			if err != nil {
				return err
			}
			if !ok {
				// Another credited row already owns this transfer identity, or a
				// concurrent pass changed the row; mark a still-confirmed duplicate
				// ignored so it is not re-verified on every tick.
				if err := ignoreDeposit(d, "already credited or duplicate"); err != nil {
					return err
				}
				continue
			}
			log.Info("donation deposit credited", zap.Int64("user_id", d.UserID), zap.Int64("deposit_id", d.ID),
				zap.Int64("stars", credited.StarsCredited), zap.Int64("usd_micros", credited.USDValueMicros))
			if s.notifier != nil {
				assetSymbol := chain.NativeSymbol
				if d.TokenSymbol != "" {
					assetSymbol = d.TokenSymbol
				}
				notifyDeposit := d
				notifyDeposit.Status = domain.DonationDepositCredited
				notifyDeposit.StarsCredited = credited.StarsCredited
				notifyDeposit.USDValueMicros = credited.USDValueMicros
				s.notifier.NotifyDonationCredited(ctx, domain.DonationCreditNotice{
					UserID: d.UserID, ChainName: chain.Name, AssetSymbol: assetSymbol,
					AssetDecimals: decimals, Deposit: notifyDeposit,
				})
			}
		}
		if len(confirmed) < 100 {
			return nil
		}
		nextAfter := confirmed[len(confirmed)-1].ID
		if nextAfter <= afterID {
			return nil
		}
		afterID = nextAfter
	}
}
