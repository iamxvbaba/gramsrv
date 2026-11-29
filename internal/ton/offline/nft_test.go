package offline

import (
	"context"
	"errors"
	"testing"

	"github.com/xssnick/tonutils-go/address"

	"telesrv/internal/ton"
)

func testAddr(seed byte) string {
	hash := make([]byte, 32)
	for i := range hash {
		hash[i] = seed + byte(i)
	}
	return address.NewAddress(0, 0, hash).String()
}

func TestOfflineNFTMintTransferAndQuery(t *testing.T) {
	c := New(ton.NetworkMainnet)
	ctx := context.Background()
	owner, other := testAddr(1), testAddr(50)

	item, err := c.MintNFT(ctx, ton.NFTMintRequest{Collection: "coll", Index: 1, Owner: owner, Metadata: "uri"})
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	if !item.Initialized || item.Owner != owner || item.Address == "" {
		t.Fatalf("unexpected item %+v", item)
	}
	if _, found, _ := c.NFT(ctx, "coll", 1); !found {
		t.Fatal("minted item not found")
	}
	owned, _, err := c.NFTsByOwner(ctx, owner, 10, "")
	if err != nil || len(owned) != 1 {
		t.Fatalf("NFTsByOwner = %+v err=%v", owned, err)
	}

	if err := c.TransferNFT(ctx, ton.NFTTransferRequest{Collection: "coll", Index: 1, From: owner, To: other}); err != nil {
		t.Fatalf("transfer: %v", err)
	}
	moved, _, _ := c.NFT(ctx, "coll", 1)
	if moved.Owner != other {
		t.Fatalf("owner = %s, want %s", moved.Owner, other)
	}
	if err := c.TransferNFT(ctx, ton.NFTTransferRequest{Collection: "coll", Index: 1, From: owner, To: other}); !errors.Is(err, ton.ErrNFTNotOwned) {
		t.Fatalf("stale owner transfer err = %v", err)
	}
	if err := c.TransferNFT(ctx, ton.NFTTransferRequest{Collection: "coll", Index: 9, From: other, To: owner}); !errors.Is(err, ton.ErrNFTNotFound) {
		t.Fatalf("missing transfer err = %v", err)
	}
}

func TestOfflineNFTPagesByOwner(t *testing.T) {
	c := New(ton.NetworkMainnet)
	ctx := context.Background()
	owner := testAddr(7)
	for i := int64(0); i < 3; i++ {
		if _, err := c.MintNFT(ctx, ton.NFTMintRequest{Collection: "coll", Index: i, Owner: owner}); err != nil {
			t.Fatalf("mint %d: %v", i, err)
		}
	}
	page, cursor, err := c.NFTsByOwner(ctx, owner, 2, "")
	if err != nil || len(page) != 2 || cursor == "" {
		t.Fatalf("page=%d cursor=%q err=%v", len(page), cursor, err)
	}
	next, cursor2, err := c.NFTsByOwner(ctx, owner, 2, cursor)
	if err != nil || len(next) != 1 || cursor2 != "" {
		t.Fatalf("next=%d cursor=%q err=%v", len(next), cursor2, err)
	}
}
