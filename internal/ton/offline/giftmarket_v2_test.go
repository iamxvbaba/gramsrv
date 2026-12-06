package offline

import (
	"context"
	"testing"
	"time"

	"github.com/xssnick/tonutils-go/address"

	"telesrv/internal/ton"
)

func v2TestAddress(fill byte) string {
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = fill
	}
	return address.NewAddress(0, 0, raw).String()
}

func mustParseAddr(t *testing.T, raw string) *address.Address {
	t.Helper()
	addr, err := ton.ParseAddress(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return addr
}

func TestGiftMarketV2SaleAndOfferLifecycle(t *testing.T) {
	ctx := context.Background()
	market := v2TestAddress(3)
	seller := v2TestAddress(1)
	buyer := v2TestAddress(2)

	chain := New(ton.NetworkTestnet)
	chain.SetGiftMarketAddress(market)
	chain.SetGiftMarketABI(ton.ABIV2)
	if chain.GiftMarketABI() != ton.ABIV2 {
		t.Fatal("ABI not set to v2")
	}

	saleItem, err := chain.MintNFT(ctx, ton.NFTMintRequest{Collection: v2TestAddress(9), Index: 1, Owner: seller})
	if err != nil {
		t.Fatalf("mint sale item: %v", err)
	}
	saleAddr := mustParseAddr(t, saleItem.Address)
	sellerAddr := mustParseAddr(t, seller)
	buyerAddr := mustParseAddr(t, buyer)

	// List, then buy: the item leaves escrow for the buyer's recipient address.
	create, err := ton.BuildGiftV2SaleCreateBody(1, saleAddr, sellerAddr, sellerAddr, 500, 0, 0, 0, ton.SaleCreateModeFixed)
	if err != nil {
		t.Fatalf("sale create: %v", err)
	}
	if err := chain.ApplyGiftMarket(seller, create); err != nil {
		t.Fatalf("apply sale create: %v", err)
	}
	sale, ok, err := chain.GiftSale(ctx, saleItem.Address)
	if err != nil || !ok || !sale.Listed || !sale.Fixed || sale.Price != 500 || sale.Owner != seller {
		t.Fatalf("sale after create = %+v ok=%v err=%v", sale, ok, err)
	}

	buy, err := ton.BuildGiftV2SaleBuyBody(2, saleAddr, buyerAddr, 500)
	if err != nil {
		t.Fatalf("sale buy: %v", err)
	}
	if err := chain.ApplyGiftMarket(buyer, buy); err != nil {
		t.Fatalf("apply sale buy: %v", err)
	}
	if sale, ok, _ := chain.GiftSale(ctx, saleItem.Address); !ok || sale.Listed {
		t.Fatalf("sale after buy = %+v ok=%v", sale, ok)
	}
	if nft, found, err := chain.NFT(ctx, v2TestAddress(9), 1); err != nil || !found || nft.Owner != buyer {
		t.Fatalf("buyer does not own item after buy: %+v found=%v err=%v", nft, found, err)
	}

	// Offer lifecycle on a second item.
	offerItem, err := chain.MintNFT(ctx, ton.NFTMintRequest{Collection: v2TestAddress(9), Index: 2, Owner: seller})
	if err != nil {
		t.Fatalf("mint offer item: %v", err)
	}
	offerAddr := mustParseAddr(t, offerItem.Address)

	offerFund, err := ton.BuildGiftV2OfferCreateBody(3, offerAddr, buyerAddr, 300, uint32(time.Now().Unix())+3600, 0, 55)
	if err != nil {
		t.Fatalf("offer create: %v", err)
	}
	if err := chain.ApplyGiftMarket(buyer, offerFund); err != nil {
		t.Fatalf("apply offer create: %v", err)
	}
	offer, ok, err := chain.GiftOffer(ctx, 55)
	if err != nil || !ok || offer.State != ton.GiftOfferPending || offer.Amount != 300 || offer.Buyer != buyer || offer.Recipient != buyer {
		t.Fatalf("offer after create = %+v ok=%v err=%v", offer, ok, err)
	}

	accept, err := ton.BuildGiftV2OfferAcceptBody(4, offerAddr, sellerAddr, 55)
	if err != nil {
		t.Fatalf("offer accept: %v", err)
	}
	if err := chain.ApplyGiftMarket(seller, accept); err != nil {
		t.Fatalf("apply offer accept: %v", err)
	}
	if offer, ok, _ := chain.GiftOffer(ctx, 55); !ok || offer.State != ton.GiftOfferAccepted {
		t.Fatalf("offer after accept = %+v ok=%v", offer, ok)
	}
	if nft, found, err := chain.NFT(ctx, v2TestAddress(9), 2); err != nil || !found || nft.Owner != buyer {
		t.Fatalf("offer recipient does not own item after accept: %+v found=%v err=%v", nft, found, err)
	}
}

func TestGiftMarketV2ExpiredOfferRefunds(t *testing.T) {
	ctx := context.Background()
	market := v2TestAddress(3)
	seller := v2TestAddress(1)
	buyer := v2TestAddress(2)

	chain := New(ton.NetworkTestnet)
	chain.SetGiftMarketAddress(market)
	chain.SetGiftMarketABI(ton.ABIV2)

	item, err := chain.MintNFT(ctx, ton.NFTMintRequest{Collection: v2TestAddress(9), Index: 5, Owner: seller})
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	itemAddr := mustParseAddr(t, item.Address)
	buyerAddr := mustParseAddr(t, buyer)

	// An already-expired offer: anyone may submit the external refund op.
	expired, err := ton.BuildGiftV2OfferCreateBody(1, itemAddr, buyerAddr, 100, uint32(time.Now().Unix())-1, 0, 77)
	if err != nil {
		t.Fatalf("offer create: %v", err)
	}
	if err := chain.ApplyGiftMarket(buyer, expired); err != nil {
		t.Fatalf("apply offer create: %v", err)
	}
	expire, err := ton.BuildGiftV2OfferActionBody(ton.GiftV2OfferExpireOp, 2, itemAddr, 77)
	if err != nil {
		t.Fatalf("offer expire: %v", err)
	}
	// A third party (the seller, not the buyer) submits the permissionless refund.
	if err := chain.ApplyGiftMarket(seller, expire); err != nil {
		t.Fatalf("apply offer expire: %v", err)
	}
	if offer, ok, _ := chain.GiftOffer(ctx, 77); !ok || offer.State != ton.GiftOfferExpired {
		t.Fatalf("offer after expire = %+v ok=%v", offer, ok)
	}
}
