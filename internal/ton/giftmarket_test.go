package ton

import (
	"bytes"
	"testing"

	"github.com/xssnick/tonutils-go/address"
)

func giftMarketTestAddress(fill byte) *address.Address {
	return address.NewAddress(0, 0, bytes.Repeat([]byte{fill}, 32))
}

func TestGiftMarketBodiesRoundTrip(t *testing.T) {
	item := giftMarketTestAddress(7)

	list, err := BuildGiftSaleListBody(11, item, 500, true)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	msg, ok, err := ParseGiftMarketBody(list)
	if err != nil || !ok || msg.Op != GiftMarketListOp || msg.Price != 500 || !msg.Fixed || msg.Item.String() != item.String() || msg.QueryID != 11 {
		t.Fatalf("list round trip = %+v ok=%v err=%v", msg, ok, err)
	}

	update, err := BuildGiftSaleUpdatePriceBody(12, item, 700)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if msg, ok, _ := ParseGiftMarketBody(update); !ok || msg.Price != 700 || msg.Op != GiftMarketUpdatePriceOp {
		t.Fatalf("update round trip = %+v ok=%v", msg, ok)
	}

	cancel, err := BuildGiftSaleCancelBody(13, item)
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if msg, ok, _ := ParseGiftMarketBody(cancel); !ok || msg.Op != GiftMarketCancelSaleOp || msg.Item.String() != item.String() {
		t.Fatalf("cancel round trip = %+v ok=%v", msg, ok)
	}

	buy, err := BuildGiftBuyBody(14, item, 900)
	if err != nil {
		t.Fatalf("buy: %v", err)
	}
	if msg, ok, _ := ParseGiftMarketBody(buy); !ok || msg.Op != GiftMarketBuyOp || msg.ExpectedPrice != 900 {
		t.Fatalf("buy round trip = %+v ok=%v", msg, ok)
	}

	offer, err := BuildGiftOfferBody(15, item, 300, 3600, 42)
	if err != nil {
		t.Fatalf("offer: %v", err)
	}
	if msg, ok, _ := ParseGiftMarketBody(offer); !ok || msg.Op != GiftMarketOfferOp || msg.Amount != 300 || msg.Duration != 3600 || msg.OfferID != 42 {
		t.Fatalf("offer round trip = %+v ok=%v", msg, ok)
	}

	for _, op := range []uint32{GiftMarketAcceptOfferOp, GiftMarketDeclineOfferOp, GiftMarketCancelOfferOp} {
		action, err := BuildGiftOfferActionBody(op, 16, item, 42)
		if err != nil {
			t.Fatalf("action %#x: %v", op, err)
		}
		msg, ok, err := ParseGiftMarketBody(action)
		if err != nil || !ok || msg.Op != op || msg.OfferID != 42 || msg.Item.String() != item.String() {
			t.Fatalf("action %#x round trip = %+v ok=%v err=%v", op, msg, ok, err)
		}
	}
}

func TestGiftMarketParseRejectsForeignBody(t *testing.T) {
	// A TEP-62 NFT transfer body is not a marketplace message.
	body, err := BuildNFTTransferBody(1, giftMarketTestAddress(2), nil, 0)
	if err != nil {
		t.Fatalf("nft body: %v", err)
	}
	if _, ok, err := ParseGiftMarketBody(body); err != nil || ok {
		t.Fatalf("foreign body parsed as marketplace: ok=%v err=%v", ok, err)
	}
	if _, ok, _ := ParseGiftMarketBody(nil); ok {
		t.Fatal("nil body parsed as marketplace")
	}
}

func TestGiftMarketBuildersRejectBadInput(t *testing.T) {
	item := giftMarketTestAddress(1)
	if _, err := BuildGiftSaleListBody(1, nil, 1, true); err == nil {
		t.Fatal("list accepted nil item")
	}
	if _, err := BuildGiftSaleListBody(1, item, -1, true); err == nil {
		t.Fatal("list accepted negative price")
	}
	if _, err := BuildGiftOfferBody(1, item, 0, 10, 1); err == nil {
		t.Fatal("offer accepted zero amount")
	}
	if _, err := BuildGiftOfferBody(1, item, 1, 10, 0); err == nil {
		t.Fatal("offer accepted zero id")
	}
	if _, err := BuildGiftOfferActionBody(0xdead, 1, item, 1); err == nil {
		t.Fatal("action accepted unknown op")
	}
}
