package ton

import (
	"math/big"
	"testing"
)

func TestAuctionV2BodiesRoundTrip(t *testing.T) {
	hash := AuctionNameHash("collectible")
	if len(hash) != 32 {
		t.Fatalf("name hash length = %d", len(hash))
	}
	owner := giftMarketTestAddress(1)

	open, err := BuildAuctionOpenBody(1, hash, 1000, 1_700_000_000, owner)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	msg, ok, err := ParseAuctionV2Body(open)
	if err != nil || !ok || msg.Op != AuctionV2OpenOp || msg.MinBid != 1000 ||
		msg.EndsAt != 1_700_000_000 || msg.Owner.String() != owner.String() ||
		msg.NameHash.Cmp(new(big.Int).SetBytes(hash)) != 0 {
		t.Fatalf("open round trip = %+v ok=%v err=%v", msg, ok, err)
	}

	bid, err := BuildAuctionBidBody(2, hash, 2000)
	if err != nil {
		t.Fatalf("bid: %v", err)
	}
	if m, ok, _ := ParseAuctionV2Body(bid); !ok || m.Op != AuctionV2BidOp || m.Amount != 2000 {
		t.Fatalf("bid round trip = %+v ok=%v", m, ok)
	}

	settle, err := BuildAuctionSettleBody(3, hash)
	if err != nil {
		t.Fatalf("settle: %v", err)
	}
	if m, ok, _ := ParseAuctionV2Body(settle); !ok || m.Op != AuctionV2SettleOp {
		t.Fatalf("settle round trip = %+v ok=%v", m, ok)
	}
}

func TestAuctionV2ParsersRejectForeignBody(t *testing.T) {
	body, err := BuildNFTTransferBody(1, giftMarketTestAddress(2), nil, 0)
	if err != nil {
		t.Fatalf("nft body: %v", err)
	}
	if _, ok, err := ParseAuctionV2Body(body); err != nil || ok {
		t.Fatalf("foreign body parsed as auction v2: ok=%v err=%v", ok, err)
	}
	if _, ok, _ := ParseAuctionV2Body(nil); ok {
		t.Fatal("nil body parsed as auction v2")
	}
}

func TestAuctionV2BuildersRejectBadInput(t *testing.T) {
	hash := AuctionNameHash("x")
	if _, err := BuildAuctionOpenBody(1, hash[:16], 1, 0, giftMarketTestAddress(1)); err == nil {
		t.Fatal("open accepted a short name hash")
	}
	if _, err := BuildAuctionBidBody(1, hash, 0); err == nil {
		t.Fatal("bid accepted zero amount")
	}
	if _, err := BuildAuctionSettleBody(1, hash[:16]); err == nil {
		t.Fatal("settle accepted a short name hash")
	}
}
