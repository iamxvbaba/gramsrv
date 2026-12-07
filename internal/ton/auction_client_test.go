package ton

import (
	"bytes"
	"math/big"
	"testing"

	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tvm/cell"
)

func addrSlice(seed byte) *cell.Slice {
	hash := bytes.Repeat([]byte{seed}, 32)
	slice, err := cell.BeginCell().MustStoreAddr(address.NewAddress(0, 0, hash)).EndCell().BeginParse()
	if err != nil {
		panic(err)
	}
	return slice
}

// TestParseAuctionV2Tuple pins the contract's AuctionState field order
// (owner, min_bid, highest_bid, highest_bidder, ends_at, settled), matching
// contracts/auction/contracts/Auction.tolk's `auctionData` getter.
func TestParseAuctionV2Tuple(t *testing.T) {
	tuple := []any{
		addrSlice(1),              // owner
		big.NewInt(1_000_000_000), // minBid
		big.NewInt(2_000_000_000), // highestBid
		addrSlice(2),              // highestBidder
		big.NewInt(1_700_000_000), // endsAt
		big.NewInt(0),             // settled
	}
	auction, ok, err := parseAuctionV2Tuple(tuple, "durov")
	if err != nil || !ok {
		t.Fatalf("parse: ok=%v err=%v", ok, err)
	}
	if auction.Name != "durov" || auction.MinBid != 1_000_000_000 || auction.HighestBid != 2_000_000_000 || auction.Settled {
		t.Fatalf("auction = %+v", auction)
	}
	if auction.EndTime.Unix() != 1_700_000_000 {
		t.Fatalf("end time = %v", auction.EndTime)
	}
	if auction.Owner != address.NewAddress(0, 0, bytes.Repeat([]byte{1}, 32)).String() {
		t.Fatalf("owner = %q", auction.Owner)
	}
	if auction.HighestBidder != address.NewAddress(0, 0, bytes.Repeat([]byte{2}, 32)).String() {
		t.Fatalf("bidder = %q", auction.HighestBidder)
	}
}

// TestParseAuctionV2TupleNullBidder covers an auction with no bid yet: the
// nullable highestBidder field is a null stack entry.
func TestParseAuctionV2TupleNullBidder(t *testing.T) {
	tuple := []any{
		addrSlice(1),
		big.NewInt(1_000_000),
		big.NewInt(0),
		nil, // highestBidder
		big.NewInt(1_700_000_000),
		big.NewInt(-1), // settled = true
	}
	auction, ok, err := parseAuctionV2Tuple(tuple, "durov")
	if err != nil || !ok {
		t.Fatalf("parse: ok=%v err=%v", ok, err)
	}
	if auction.HighestBidder != "" || !auction.Settled {
		t.Fatalf("auction = %+v", auction)
	}
}

func TestParseAuctionV2TupleNullIsNotFound(t *testing.T) {
	if _, ok, err := parseAuctionV2Tuple([]any{nil}, "durov"); ok || err != nil {
		t.Fatalf("null tuple: ok=%v err=%v, want not found", ok, err)
	}
	if _, ok, err := parseAuctionV2Tuple(nil, "durov"); ok || err != nil {
		t.Fatalf("empty tuple: ok=%v err=%v, want not found", ok, err)
	}
}

func TestParseAuctionV2TupleShortIsError(t *testing.T) {
	if _, _, err := parseAuctionV2Tuple([]any{addrSlice(1), big.NewInt(1)}, "durov"); err == nil {
		t.Fatal("short tuple should be an error, not fabricated state")
	}
}
