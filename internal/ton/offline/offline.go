// Package offline is an in-memory TON chain used for development and tests.
//
// It implements the same ton.Chain surface as the real client: accounts have a
// balance and a sequence number, a signed wallet-engine external message moves
// value, and the deployment StateInit activates an account. Value movements are
// recorded so an account's history can be paged like the real network's.
//
// It is a simulator, not a TVM: it understands wallet-engine transfers and
// nothing else. It exists so the whole wallet path (create, fund, transfer,
// history) can run with TELESRV_TON_NETWORK=offline and no internet connection.
package offline

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tlb"

	"telesrv/internal/ton"
)

var (
	// ErrSeqnoMismatch reports a replayed or out-of-order external message.
	ErrSeqnoMismatch = errors.New("offline chain: sequence number mismatch")
	// ErrInsufficientBalance reports a transfer the sender cannot cover.
	ErrInsufficientBalance = errors.New("offline chain: insufficient balance")
	// ErrBadDeploy reports a StateInit that does not hash to the target address.
	ErrBadDeploy = errors.New("offline chain: state init does not match address")
)

type account struct {
	active  bool
	balance int64
	seqno   uint32
}

// Chain is a thread-safe in-memory chain.
type Chain struct {
	mu       sync.Mutex
	network  ton.Network
	accounts map[string]*account
	history  []ton.Transaction
	fee      int64
	now      func() time.Time

	nfts          map[string]ton.NFTItem
	nftByAddress  map[string]string
	auctions      map[int64]*ton.Auction
	bids          map[int64][]ton.AuctionBid
	nextAuctionID int64

	auctionAddr   string
	auctionByHash map[string]*ton.Auction
	nextAuctionV2 int64

	giftMarketAddr string
	giftMarketABI  ton.ABIVersion
	giftSales      map[string]*ton.GiftSale
	giftOffers     map[int64]*ton.GiftOffer
	giftItemOffers map[string][]int64

	staking *stakingPool
}

// New returns an empty offline chain for the given network.
func New(network ton.Network) *Chain {
	return &Chain{
		network:        network,
		accounts:       map[string]*account{},
		nfts:           map[string]ton.NFTItem{},
		nftByAddress:   map[string]string{},
		auctions:       map[int64]*ton.Auction{},
		bids:           map[int64][]ton.AuctionBid{},
		auctionByHash:  map[string]*ton.Auction{},
		giftSales:      map[string]*ton.GiftSale{},
		giftOffers:     map[int64]*ton.GiftOffer{},
		giftItemOffers: map[string][]int64{},
		giftMarketABI:  ton.ABIV1,
		staking:        newStakingPool(),
		now:            time.Now,
	}
}

// SetFee sets the flat network fee charged on every outgoing transfer. It is
// zero by default so balances are deterministic in tests.
func (c *Chain) SetFee(nanoton int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fee = nanoton
}

// SetClock overrides the timestamp source (tests).
func (c *Chain) SetClock(now func() time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = now
}

// Network reports the simulated chain's network.
func (c *Chain) Network() ton.Network { return c.network }

// Credit adds value to an address, creating it if needed. It is how a test or a
// dev faucet funds a wallet.
func (c *Chain) Credit(raw string, nanoton int64) error {
	addr, err := ton.ParseAddress(raw)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	a := c.accounts[addr.String()]
	if a == nil {
		a = &account{}
		c.accounts[addr.String()] = a
	}
	a.balance += nanoton
	return nil
}

// Debit removes value from an address, refusing to go negative.
func (c *Chain) Debit(raw string, nanoton int64) error {
	addr, err := ton.ParseAddress(raw)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	a := c.accounts[addr.String()]
	if a == nil || a.balance < nanoton {
		return ErrInsufficientBalance
	}
	a.balance -= nanoton
	return nil
}

// Balance is a convenience read for tests.
func (c *Chain) Balance(raw string) int64 {
	acc, err := c.Account(context.Background(), raw)
	if err != nil {
		return 0
	}
	return acc.BalanceNanoton
}

// Account reports whether the address is deployed and its balance.
func (c *Chain) Account(_ context.Context, raw string) (ton.Account, error) {
	addr, err := ton.ParseAddress(raw)
	if err != nil {
		return ton.Account{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	a := c.accounts[addr.String()]
	if a == nil {
		return ton.Account{Active: false}, nil
	}
	return ton.Account{Active: a.active, BalanceNanoton: a.balance}, nil
}

// Seqno reports the wallet's replay counter. An unknown or undeployed account
// has sequence number zero.
func (c *Chain) Seqno(_ context.Context, raw string) (uint32, error) {
	addr, err := ton.ParseAddress(raw)
	if err != nil {
		return 0, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	a := c.accounts[addr.String()]
	if a == nil {
		return 0, nil
	}
	return a.seqno, nil
}

// SendExternal applies one signed wallet-engine external message.
func (c *Chain) SendExternal(_ context.Context, msg *tlb.ExternalMessage) error {
	transfer, err := ton.ParseWalletEngineExternal(msg)
	if err != nil {
		return err
	}
	if msg.DstAddr == nil || transfer.Dest == nil {
		return fmt.Errorf("%w: missing address", ton.ErrWalletEngine)
	}
	senderKey := msg.DstAddr.String()
	destKey := transfer.Dest.String()

	c.mu.Lock()
	defer c.mu.Unlock()
	sender, existed := c.accounts[senderKey]
	if sender == nil {
		sender = &account{}
		c.accounts[senderKey] = sender
	}
	priorSender := *sender
	rollbackSender := func() {
		if !existed {
			delete(c.accounts, senderKey)
			return
		}
		*sender = priorSender
	}
	if msg.StateInit != nil && !sender.active {
		if err := verifyDeploy(msg.StateInit, senderKey); err != nil {
			rollbackSender()
			return err
		}
		sender.active = true
	}
	if sender.active && transfer.Seqno != sender.seqno {
		rollbackSender()
		return fmt.Errorf("%w: got %d want %d", ErrSeqnoMismatch, transfer.Seqno, sender.seqno)
	}

	// A staking body to the configured pool is authoritative: apply the pool
	// semantics directly and do not also move the attached message value. Doing
	// both would debit a deposit twice and, for a withdrawal whose prepared value
	// equals its amount, cancel the payout (owner credited and debited the same
	// amount, losing only the fee).
	if c.staking != nil && c.staking.address != "" && destKey == c.staking.address && transfer.Body != nil {
		if stakingMsg, ok, err := ton.ParseStakingBody(transfer.Body); err == nil && ok {
			if sender.balance < c.fee {
				rollbackSender()
				return ErrInsufficientBalance
			}
			sender.balance -= c.fee
			sender.seqno = transfer.Seqno + 1
			if _, err := c.applyStakingLocked(senderKey, stakingMsg); err != nil {
				rollbackSender()
				return err
			}
			hash := ""
			if msg.Body != nil {
				hash = hex.EncodeToString(msg.Body.Hash())
			}
			c.history = append(c.history, ton.Transaction{
				Hash:          hash,
				From:          senderKey,
				To:            destKey,
				AmountNanoton: stakingMsg.Amount,
				Comment:       transfer.Comment,
				Date:          int(c.now().Unix()),
				Seqno:         transfer.Seqno,
			})
			return nil
		}
	}

	total := transfer.AmountNanoton + c.fee
	if sender.balance < total {
		rollbackSender()
		return ErrInsufficientBalance
	}
	sender.balance -= total
	sender.seqno = transfer.Seqno + 1

	dest := c.accounts[destKey]
	if dest == nil {
		dest = &account{}
		c.accounts[destKey] = dest
	}
	dest.balance += transfer.AmountNanoton

	// An internal message whose body is a TEP-62 transfer to a known item moves
	// that item's ownership.
	if key, ok := c.nftByAddress[destKey]; ok && transfer.Body != nil {
		if payload, err := ton.ParseNFTTransferBody(transfer.Body); err == nil && payload.NewOwner != nil {
			item := c.nfts[key]
			item.Owner = payload.NewOwner.String()
			c.nfts[key] = item
		}
	}

	// An internal message to the configured gift marketplace carrying a
	// marketplace body applies the corresponding listing/offer transition.
	if c.giftMarketAddr != "" && destKey == c.giftMarketAddr && transfer.Body != nil {
		c.applyGiftMarketLocked(senderKey, transfer.Body)
	}

	// An internal message to the configured name-auction contract applies the
	// on-chain auction body.
	if c.auctionAddr != "" && destKey == c.auctionAddr && transfer.Body != nil {
		_ = c.applyAuctionV2FromLocked(senderKey, transfer.Body)
	}

	hash := ""
	if msg.Body != nil {
		hash = hex.EncodeToString(msg.Body.Hash())
	}
	c.history = append(c.history, ton.Transaction{
		Hash:          hash,
		From:          senderKey,
		To:            destKey,
		AmountNanoton: transfer.AmountNanoton,
		Comment:       transfer.Comment,
		Date:          int(c.now().Unix()),
		Seqno:         transfer.Seqno,
	})
	return nil
}

func verifyDeploy(stateInit *tlb.StateInit, want string) error {
	init, err := tlb.ToCell(*stateInit)
	if err != nil {
		return err
	}
	addr := address.NewAddress(0, 0, init.Hash())
	if addr.String() != want {
		return ErrBadDeploy
	}
	return nil
}

// Transactions implements ton.HistoryChain. The cursor is the offset into the
// account's own newest-first list, encoded as a decimal string.
func (c *Chain) Transactions(_ context.Context, raw string, limit int, cursor string) ([]ton.Transaction, string, error) {
	addr, err := ton.ParseAddress(raw)
	if err != nil {
		return nil, "", err
	}
	key := addr.String()
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	offset := 0
	if cursor != "" {
		parsed, err := strconv.Atoi(cursor)
		if err != nil || parsed < 0 {
			return nil, "", fmt.Errorf("%w: bad cursor", ton.ErrConfig)
		}
		offset = parsed
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	matched := make([]ton.Transaction, 0, len(c.history))
	for i := len(c.history) - 1; i >= 0; i-- {
		tx := c.history[i]
		if tx.From == key || tx.To == key {
			matched = append(matched, tx)
		}
	}
	if offset >= len(matched) {
		return []ton.Transaction{}, "", nil
	}
	end := offset + limit
	next := ""
	if end < len(matched) {
		next = strconv.Itoa(end)
	} else {
		end = len(matched)
	}
	return matched[offset:end], next, nil
}
