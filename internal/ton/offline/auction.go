package offline

import (
	"context"
	"slices"
	"time"

	"telesrv/internal/ton"
)

func normalizeAddressOrEmpty(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	addr, err := ton.ParseAddress(raw)
	if err != nil {
		return "", ton.ErrAuctionInputInvalid
	}
	return addr.String(), nil
}

// CreateAuction implements ton.AuctionChain.
func (c *Chain) CreateAuction(_ context.Context, req ton.AuctionCreateRequest) (ton.Auction, error) {
	if req.Name == "" || req.MinBid < 0 || req.Ends.IsZero() {
		return ton.Auction{}, ton.ErrAuctionInputInvalid
	}
	owner, err := normalizeAddressOrEmpty(req.Owner)
	if err != nil {
		return ton.Auction{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextAuctionID++
	auction := ton.Auction{
		ID:        c.nextAuctionID,
		Name:      req.Name,
		MinBid:    req.MinBid,
		Owner:     owner,
		EndTime:   req.Ends.UTC(),
		CreatedAt: c.now().UTC(),
	}
	c.auctions[auction.ID] = &auction
	return auction, nil
}

// BidAuction implements ton.AuctionChain.
func (c *Chain) BidAuction(_ context.Context, auctionID int64, bidder string, amount int64, now time.Time) (ton.Auction, error) {
	addr, err := ton.ParseAddress(bidder)
	if err != nil {
		return ton.Auction{}, ton.ErrAuctionInputInvalid
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	auction, ok := c.auctions[auctionID]
	if !ok {
		return ton.Auction{}, ton.ErrAuctionNotFound
	}
	if auction.Settled || !now.Before(auction.EndTime) {
		return ton.Auction{}, ton.ErrAuctionClosed
	}
	if amount < auction.MinBid || amount <= auction.HighestBid {
		return ton.Auction{}, ton.ErrAuctionBidTooLow
	}
	auction.HighestBid = amount
	auction.HighestBidder = addr.String()
	c.bids[auctionID] = append(c.bids[auctionID], ton.AuctionBid{AuctionID: auctionID, Bidder: addr.String(), Amount: amount, Date: now.UTC()})
	return *auction, nil
}

// SettleAuction implements ton.AuctionChain. It can only settle after the end
// time; the highest bidder becomes the owner.
func (c *Chain) SettleAuction(_ context.Context, auctionID int64, now time.Time) (ton.Auction, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	auction, ok := c.auctions[auctionID]
	if !ok {
		return ton.Auction{}, ton.ErrAuctionNotFound
	}
	if auction.Settled || now.Before(auction.EndTime) {
		return ton.Auction{}, ton.ErrAuctionClosed
	}
	auction.Settled = true
	if auction.HighestBidder != "" {
		auction.Owner = auction.HighestBidder
	}
	return *auction, nil
}

// Auction implements ton.AuctionChain.
func (c *Chain) Auction(_ context.Context, auctionID int64) (ton.Auction, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	auction, ok := c.auctions[auctionID]
	if !ok {
		return ton.Auction{}, false, nil
	}
	return *auction, true, nil
}

// Bids implements ton.AuctionChain.
func (c *Chain) Bids(_ context.Context, auctionID int64, limit int) ([]ton.AuctionBid, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.auctions[auctionID]; !ok {
		return nil, ton.ErrAuctionNotFound
	}
	list := slices.Clone(c.bids[auctionID])
	slices.Reverse(list)
	if len(list) > limit {
		list = list[:limit]
	}
	return list, nil
}
