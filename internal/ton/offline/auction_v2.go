package offline

import (
	"context"
	"encoding/hex"
	"slices"
	"time"

	"github.com/xssnick/tonutils-go/tvm/cell"

	"telesrv/internal/ton"
)

// SetAuctionAddress configures the name-auction contract the simulator applies
// on-chain auction bodies for. Empty or invalid disables it.
func (c *Chain) SetAuctionAddress(raw string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if raw == "" {
		c.auctionAddr = ""
		return
	}
	addr, err := ton.ParseAddress(raw)
	if err != nil {
		c.auctionAddr = ""
		return
	}
	c.auctionAddr = addr.String()
}

// AuctionAddress reports the configured auction contract, if any.
func (c *Chain) AuctionAddress() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.auctionAddr
}

// AuctionV2ByHash returns the on-chain auction for a name, if any.
func (c *Chain) AuctionV2ByHash(ctx context.Context, name string) (ton.Auction, bool, error) {
	key := hex.EncodeToString(ton.AuctionNameHash(name))
	c.mu.Lock()
	defer c.mu.Unlock()
	auction, ok := c.auctionByHash[key]
	if !ok {
		return ton.Auction{}, false, nil
	}
	return *auction, true, nil
}

// AuctionV2Bids returns the on-chain bids for a name, newest first.
func (c *Chain) AuctionV2Bids(_ context.Context, name string, limit int) ([]ton.AuctionBid, error) {
	key := hex.EncodeToString(ton.AuctionNameHash(name))
	c.mu.Lock()
	defer c.mu.Unlock()
	auction, ok := c.auctionByHash[key]
	if !ok {
		return nil, ton.ErrAuctionNotFound
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	list := slices.Clone(c.bids[auction.ID])
	slices.Reverse(list)
	if len(list) > limit {
		list = list[:limit]
	}
	return list, nil
}

// ApplyAuctionV2 applies one on-chain auction body from a sender. Public seam
// for tests; production applies bodies through SendExternal.
func (c *Chain) ApplyAuctionV2(senderAddress string, body *cell.Cell) error {
	sender, err := ton.ParseAddress(senderAddress)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.auctionAddr == "" {
		return ton.ErrAuctionInputInvalid
	}
	return c.applyAuctionV2FromLocked(sender.String(), body)
}

func (c *Chain) applyAuctionV2FromLocked(senderKey string, body *cell.Cell) error {
	msg, ok, err := ton.ParseAuctionV2Body(body)
	if err != nil {
		return err
	}
	if !ok || msg.NameHash == nil {
		return nil
	}
	key := hex.EncodeToString(msg.NameHash.FillBytes(make([]byte, 32)))
	now := c.now()
	switch msg.Op {
	case ton.AuctionV2OpenOp:
		// Mirror the contract's guards: the open must name the sender as owner
		// and must not already be in the past (applyOpen asserts both).
		if msg.Owner == nil || msg.Owner.String() != senderKey {
			return ton.ErrAuctionInputInvalid
		}
		if int64(msg.EndsAt) <= now.Unix() {
			return ton.ErrAuctionInputInvalid
		}
		if _, exists := c.auctionByHash[key]; exists {
			return nil
		}
		owner := ""
		if msg.Owner != nil {
			owner = msg.Owner.String()
		}
		c.nextAuctionV2++
		c.auctionByHash[key] = &ton.Auction{
			ID:        c.nextAuctionV2,
			MinBid:    msg.MinBid,
			Owner:     owner,
			EndTime:   time.Unix(int64(msg.EndsAt), 0).UTC(),
			CreatedAt: now.UTC(),
		}
	case ton.AuctionV2BidOp:
		auction, ok := c.auctionByHash[key]
		if !ok || auction.Settled || !now.Before(auction.EndTime) {
			return ton.ErrAuctionClosed
		}
		if msg.Amount < auction.MinBid || msg.Amount <= auction.HighestBid {
			return ton.ErrAuctionBidTooLow
		}
		auction.HighestBid = msg.Amount
		auction.HighestBidder = senderKey
		c.bids[auction.ID] = append(c.bids[auction.ID], ton.AuctionBid{
			AuctionID: auction.ID, Bidder: senderKey, Amount: msg.Amount, Date: now.UTC(),
		})
	case ton.AuctionV2SettleOp:
		auction, ok := c.auctionByHash[key]
		if !ok || auction.Settled || now.Before(auction.EndTime) {
			return ton.ErrAuctionClosed
		}
		auction.Settled = true
		if auction.HighestBidder != "" {
			auction.Owner = auction.HighestBidder
		}
	}
	return nil
}

var (
	_ ton.AuctionV2Backend    = (*Chain)(nil)
	_ ton.AuctionV2Configurer = (*Chain)(nil)
)
