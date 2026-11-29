package offline

import (
	"context"
	"errors"
	"testing"
	"time"

	"telesrv/internal/ton"
)

func TestOfflineAuctionLifecycle(t *testing.T) {
	c := New(ton.NetworkMainnet)
	ctx := context.Background()
	owner, bidder, other := testAddr(1), testAddr(20), testAddr(40)
	now := time.Now()

	auction, err := c.CreateAuction(ctx, ton.AuctionCreateRequest{Name: "durov", MinBid: 100, Owner: owner, Ends: now.Add(time.Hour)})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := c.BidAuction(ctx, auction.ID, bidder, 50, now); !errors.Is(err, ton.ErrAuctionBidTooLow) {
		t.Fatalf("low bid err = %v", err)
	}
	if _, err := c.BidAuction(ctx, auction.ID, bidder, 150, now); err != nil {
		t.Fatalf("bid: %v", err)
	}
	if _, err := c.BidAuction(ctx, auction.ID, other, 150, now); !errors.Is(err, ton.ErrAuctionBidTooLow) {
		t.Fatalf("tie bid err = %v", err)
	}
	if _, err := c.SettleAuction(ctx, auction.ID, now); !errors.Is(err, ton.ErrAuctionClosed) {
		t.Fatalf("early settle err = %v", err)
	}
	settled, err := c.SettleAuction(ctx, auction.ID, now.Add(2*time.Hour))
	if err != nil || !settled.Settled || settled.Owner != bidder {
		t.Fatalf("settle = %+v err=%v", settled, err)
	}
	if _, err := c.BidAuction(ctx, auction.ID, other, 500, now.Add(2*time.Hour)); !errors.Is(err, ton.ErrAuctionClosed) {
		t.Fatalf("bid after settle err = %v", err)
	}
	bids, err := c.Bids(ctx, auction.ID, 10)
	if err != nil || len(bids) != 1 || bids[0].Amount != 150 {
		t.Fatalf("bids = %+v err=%v", bids, err)
	}
	if _, found, _ := c.Auction(ctx, 999); found {
		t.Fatal("unknown auction reported found")
	}
}
