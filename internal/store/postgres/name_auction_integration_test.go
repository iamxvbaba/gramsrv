package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"telesrv/internal/domain"
)

func TestNameAuctionStorePostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	store := NewNameAuctionStore(pool)
	name := "na-" + randomSuffix(t)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM name_auctions WHERE name=$1`, name)
	})
	now := time.Now().UTC()

	created, err := store.CreateNameAuction(ctx, domain.NameAuctionCreateRequest{
		Kind: domain.NameAuctionKindUsername, Name: name, MinBidNanoton: 1_000_000_000, OwnerAddress: "EQ-owner", EndsAt: now.Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("CreateNameAuction: %v", err)
	}
	if created.ID == 0 || created.Kind != domain.NameAuctionKindUsername {
		t.Fatalf("created = %+v", created)
	}
	// A second live auction for the same name is refused.
	if _, err := store.CreateNameAuction(ctx, domain.NameAuctionCreateRequest{
		Kind: domain.NameAuctionKindUsername, Name: name, MinBidNanoton: 0, EndsAt: now.Add(time.Hour),
	}); !errors.Is(err, domain.ErrNameAuctionAlreadyOpen) {
		t.Fatalf("duplicate open err = %v, want already open", err)
	}

	if _, err := store.BidNameAuction(ctx, domain.NameAuctionBidRequest{AuctionID: created.ID, BidderAddress: "EQ-a", AmountNanoton: 500_000_000, Date: now}); !errors.Is(err, domain.ErrNameAuctionBidTooLow) {
		t.Fatalf("low bid err = %v", err)
	}
	if _, err := store.BidNameAuction(ctx, domain.NameAuctionBidRequest{AuctionID: created.ID, BidderAddress: "EQ-a", AmountNanoton: 2_000_000_000, Date: now}); err != nil {
		t.Fatalf("bid: %v", err)
	}
	if _, err := store.BidNameAuction(ctx, domain.NameAuctionBidRequest{AuctionID: created.ID, BidderAddress: "EQ-b", AmountNanoton: 2_000_000_000, Date: now}); !errors.Is(err, domain.ErrNameAuctionBidTooLow) {
		t.Fatalf("tie bid err = %v", err)
	}
	if _, err := store.BidNameAuction(ctx, domain.NameAuctionBidRequest{AuctionID: created.ID, BidderAddress: "EQ-b", AmountNanoton: 3_000_000_000, Date: now}); err != nil {
		t.Fatalf("higher bid: %v", err)
	}
	bids, err := store.NameAuctionBids(ctx, created.ID, 10)
	if err != nil || len(bids) != 2 || bids[0].BidderAddress != "EQ-b" {
		t.Fatalf("bids = %+v err = %v", bids, err)
	}

	if _, err := store.SettleNameAuction(ctx, domain.NameAuctionSettleRequest{AuctionID: created.ID, Date: now}); !errors.Is(err, domain.ErrNameAuctionClosed) {
		t.Fatalf("early settle err = %v", err)
	}
	settled, err := store.SettleNameAuction(ctx, domain.NameAuctionSettleRequest{AuctionID: created.ID, Date: now.Add(2 * time.Hour)})
	if err != nil || !settled.Settled || settled.OwnerAddress != "EQ-b" || settled.HighestBid != 3_000_000_000 {
		t.Fatalf("settled = %+v err = %v", settled, err)
	}
	if _, err := store.SettleNameAuction(ctx, domain.NameAuctionSettleRequest{AuctionID: created.ID, Date: now.Add(3 * time.Hour)}); !errors.Is(err, domain.ErrNameAuctionClosed) {
		t.Fatalf("replay settle err = %v", err)
	}
	// After settlement the name can be re-auctioned.
	if _, err := store.CreateNameAuction(ctx, domain.NameAuctionCreateRequest{
		Kind: domain.NameAuctionKindUsername, Name: name, MinBidNanoton: 0, EndsAt: now.Add(time.Hour),
	}); err != nil {
		t.Fatalf("reopen after settle: %v", err)
	}

	byName, found, err := store.NameAuctionByName(ctx, name)
	if err != nil || !found {
		t.Fatalf("NameAuctionByName found=%v err=%v", found, err)
	}
	_ = byName
	list, err := store.ListNameAuctions(ctx, domain.NameAuctionKindUsername, 50)
	if err != nil || len(list) == 0 {
		t.Fatalf("ListNameAuctions = %d err=%v", len(list), err)
	}
}
