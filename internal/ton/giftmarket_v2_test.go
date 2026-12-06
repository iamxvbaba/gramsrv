package ton

import (
	"testing"
)

func TestGiftV2BodiesRoundTrip(t *testing.T) {
	item := giftMarketTestAddress(7)
	royalty := giftMarketTestAddress(8)
	recipient := giftMarketTestAddress(9)
	fee := giftMarketTestAddress(10)
	seller := giftMarketTestAddress(11)

	create, err := BuildGiftV2SaleCreateBody(1, item, seller, royalty, 500, 250, 100, 1_700_000_000, SaleCreateModeFixed)
	if err != nil {
		t.Fatalf("sale create: %v", err)
	}
	msg, ok, err := ParseGiftV2Body(create)
	if err != nil || !ok {
		t.Fatalf("sale create parse ok=%v err=%v", ok, err)
	}
	if msg.Op != GiftV2SaleCreateOp || msg.Price != 500 || msg.RoyaltyBps != 250 || msg.OfferMin != 100 ||
		msg.ExpiresAt != 1_700_000_000 || msg.Mode != SaleCreateModeFixed ||
		msg.Item.String() != item.String() || msg.Seller.String() != seller.String() ||
		msg.RoyaltyRecipient.String() != royalty.String() || msg.QueryID != 1 {
		t.Fatalf("sale create round trip = %+v", msg)
	}

	change, err := BuildGiftV2SaleChangePriceBody(2, item, 700)
	if err != nil {
		t.Fatalf("change price: %v", err)
	}
	if m, ok, _ := ParseGiftV2Body(change); !ok || m.Op != GiftV2SaleChangePriceOp || m.Price != 700 {
		t.Fatalf("change price round trip = %+v ok=%v", m, ok)
	}

	cancel, err := BuildGiftV2SaleCancelBody(3, item, fee)
	if err != nil {
		t.Fatalf("sale cancel: %v", err)
	}
	if m, ok, _ := ParseGiftV2Body(cancel); !ok || m.Op != GiftV2SaleCancelOp || m.FeeRecipient.String() != fee.String() {
		t.Fatalf("sale cancel round trip = %+v ok=%v", m, ok)
	}

	buy, err := BuildGiftV2SaleBuyBody(4, item, recipient, 900)
	if err != nil {
		t.Fatalf("buy: %v", err)
	}
	if m, ok, _ := ParseGiftV2Body(buy); !ok || m.Op != GiftV2SaleBuyOp || m.ExpectedPrice != 900 || m.Recipient.String() != recipient.String() {
		t.Fatalf("buy round trip = %+v ok=%v", m, ok)
	}

	offer, err := BuildGiftV2OfferCreateBody(5, item, recipient, 300, 1_700_000_000, 500, 42)
	if err != nil {
		t.Fatalf("offer create: %v", err)
	}
	if m, ok, _ := ParseGiftV2Body(offer); !ok || m.Op != GiftV2OfferCreateOp || m.Amount != 300 ||
		m.ExpiresAt != 1_700_000_000 || m.FineBps != 500 || m.OfferID != 42 || m.Recipient.String() != recipient.String() {
		t.Fatalf("offer create round trip = %+v ok=%v", m, ok)
	}

	for _, op := range []uint32{GiftV2OfferDeclineOp, GiftV2OfferExpireOp} {
		action, err := BuildGiftV2OfferActionBody(op, 6, item, 42)
		if err != nil {
			t.Fatalf("offer action %#x: %v", op, err)
		}
		if m, ok, err := ParseGiftV2Body(action); err != nil || !ok || m.Op != op || m.OfferID != 42 {
			t.Fatalf("offer action %#x round trip = %+v ok=%v err=%v", op, m, ok, err)
		}
	}

	accept, err := BuildGiftV2OfferAcceptBody(17, item, seller, 42)
	if err != nil {
		t.Fatalf("offer accept: %v", err)
	}
	if m, ok, err := ParseGiftV2Body(accept); err != nil || !ok || m.Op != GiftV2OfferAcceptOp ||
		m.OfferID != 42 || m.Seller.String() != seller.String() {
		t.Fatalf("offer accept round trip = %+v ok=%v err=%v", m, ok, err)
	}

	offerCancel, err := BuildGiftV2OfferCancelBody(7, item, fee, 42)
	if err != nil {
		t.Fatalf("offer cancel: %v", err)
	}
	if m, ok, _ := ParseGiftV2Body(offerCancel); !ok || m.Op != GiftV2OfferCancelOp || m.OfferID != 42 || m.FeeRecipient.String() != fee.String() {
		t.Fatalf("offer cancel round trip = %+v ok=%v", m, ok)
	}
}

// A v1 body must not parse as v2 and vice versa: the prefixes are disjoint.
func TestGiftV2AndV1OpcodeSetsAreDisjoint(t *testing.T) {
	item := giftMarketTestAddress(2)
	v1, err := BuildGiftBuyBody(1, item, 100)
	if err != nil {
		t.Fatalf("v1 buy: %v", err)
	}
	if _, ok, err := ParseGiftV2Body(v1); err != nil || ok {
		t.Fatalf("v1 body parsed as v2: ok=%v err=%v", ok, err)
	}
	v2, err := BuildGiftV2SaleBuyBody(1, item, item, 100)
	if err != nil {
		t.Fatalf("v2 buy: %v", err)
	}
	if _, ok, err := ParseGiftMarketBody(v2); err != nil || ok {
		t.Fatalf("v2 body parsed as v1: ok=%v err=%v", ok, err)
	}
}

func TestGiftV2ParsersRejectForeignBody(t *testing.T) {
	body, err := BuildNFTTransferBody(1, giftMarketTestAddress(2), nil, 0)
	if err != nil {
		t.Fatalf("nft body: %v", err)
	}
	if _, ok, err := ParseGiftV2Body(body); err != nil || ok {
		t.Fatalf("foreign body parsed as v2: ok=%v err=%v", ok, err)
	}
	if _, ok, _ := ParseGiftV2Body(nil); ok {
		t.Fatal("nil body parsed as v2")
	}
}

func TestGiftV2BuildersRejectBadInput(t *testing.T) {
	item := giftMarketTestAddress(1)
	if _, err := BuildGiftV2SaleCreateBody(1, nil, item, item, 1, 0, 0, 0, 0); err == nil {
		t.Fatal("sale create accepted nil item")
	}
	if _, err := BuildGiftV2SaleCreateBody(1, item, item, item, -1, 0, 0, 0, 0); err == nil {
		t.Fatal("sale create accepted negative price")
	}
	if _, err := BuildGiftV2OfferCreateBody(1, item, item, 0, 1, 0, 1); err == nil {
		t.Fatal("offer create accepted zero amount")
	}
	if _, err := BuildGiftV2OfferCreateBody(1, item, item, 1, 1, 0, 0); err == nil {
		t.Fatal("offer create accepted zero id")
	}
	if _, err := BuildGiftV2OfferActionBody(GiftV2SaleBuyOp, 1, item, 1); err == nil {
		t.Fatal("offer action accepted a sale opcode")
	}
}

func TestParseABIVersion(t *testing.T) {
	cases := map[string]ABIVersion{"": ABIV1, "v1": ABIV1, "V1": ABIV1, "1": ABIV1, "v2": ABIV2, "V2": ABIV2, "2": ABIV2}
	for raw, want := range cases {
		got, err := ParseABIVersion(raw)
		if err != nil || got != want {
			t.Fatalf("ParseABIVersion(%q) = %v, %v; want %v", raw, got, err, want)
		}
	}
	if _, err := ParseABIVersion("v9"); err == nil {
		t.Fatal("unknown version accepted")
	}
	if ABIV1.String() != "v1" || ABIV2.String() != "v2" {
		t.Fatalf("version strings = %q, %q", ABIV1, ABIV2)
	}
}
