package offline

import (
	"context"
	"testing"
	"time"

	"telesrv/internal/ton"
)

func TestAuctionV2Lifecycle(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0)
	auctionAddr := v2TestAddress(3)
	owner := v2TestAddress(1)
	bidder := v2TestAddress(2)

	chain := New(ton.NetworkTestnet)
	chain.SetAuctionAddress(auctionAddr)
	chain.SetClock(func() time.Time { return now })

	hash := ton.AuctionNameHash("collectible")
	open, err := ton.BuildAuctionOpenBody(1, hash, 1000, uint32(now.Unix())+3600, mustParseAddr(t, owner))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := chain.ApplyAuctionV2(owner, open); err != nil {
		t.Fatalf("apply open: %v", err)
	}
	auction, ok, err := chain.AuctionV2ByHash(ctx, "collectible")
	if err != nil || !ok || auction.MinBid != 1000 || auction.Owner != owner || auction.Settled {
		t.Fatalf("after open = %+v ok=%v err=%v", auction, ok, err)
	}

	bid, err := ton.BuildAuctionBidBody(2, hash, 2000)
	if err != nil {
		t.Fatalf("bid: %v", err)
	}
	if err := chain.ApplyAuctionV2(bidder, bid); err != nil {
		t.Fatalf("apply bid: %v", err)
	}
	if auction, _, _ := chain.AuctionV2ByHash(ctx, "collectible"); auction.HighestBid != 2000 || auction.HighestBidder != bidder {
		t.Fatalf("after bid = %+v", auction)
	}

	// A low bid is refused.
	low, err := ton.BuildAuctionBidBody(3, hash, 1500)
	if err != nil {
		t.Fatalf("low bid: %v", err)
	}
	if err := chain.ApplyAuctionV2(bidder, low); err == nil {
		t.Fatal("below-minimum bid was accepted")
	}

	settle, err := ton.BuildAuctionSettleBody(4, hash)
	if err != nil {
		t.Fatalf("settle: %v", err)
	}
	if err := chain.ApplyAuctionV2(bidder, settle); err == nil {
		t.Fatal("settled before the end time")
	}

	now = now.Add(2 * time.Hour)
	if err := chain.ApplyAuctionV2(bidder, settle); err != nil {
		t.Fatalf("apply settle: %v", err)
	}
	if auction, _, _ := chain.AuctionV2ByHash(ctx, "collectible"); !auction.Settled || auction.Owner != bidder {
		t.Fatalf("after settle = %+v", auction)
	}
}
