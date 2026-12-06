package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"github.com/xssnick/tonutils-go/tvm/cell"
	"go.uber.org/zap/zaptest"

	"telesrv/internal/domain"
	"telesrv/internal/ton"
	"telesrv/internal/ton/offline"
)

// With the marketplace configured for ABI v2, the Layer 234 methods emit v2
// bodies (docs/ton-abi-v2.md) carrying the caller's own wallet address where the
// v2 layouts require a recipient.
func TestLayer234OnchainGiftMarketplaceV2(t *testing.T) {
	ownerCtx := WithUserID(context.Background(), 7001)
	buyerCtx := WithUserID(context.Background(), 7002)
	market := testAddr(3)
	seller := testAddr(1)
	buyer := testAddr(2)

	chain := offline.New(ton.NetworkTestnet)
	chain.SetGiftMarketAddress(market)
	chain.SetGiftMarketABI(ton.ABIV2)

	item, err := chain.MintNFT(ownerCtx, ton.NFTMintRequest{Collection: testAddr(9), Index: 1, Owner: seller})
	if err != nil {
		t.Fatalf("mint nft: %v", err)
	}
	gift := domain.UniqueStarGift{Slug: "onchain-owl-v2", GiftAddress: item.Address, OwnerAddress: seller}
	r := New(Config{}, Deps{
		Gifts:      &onchainGiftService{unique: gift},
		GiftMarket: chain,
		Wallet: &onchainWallet{links: []domain.WalletLink{
			{UserID: 7001, Address: seller},
			{UserID: 7002, Address: buyer},
		}},
	}, zaptest.NewLogger(t), clock.System)

	// Listing builds a v2 SaleCreate body naming the seller as royalty recipient.
	pricePayload, err := r.onPaymentsUpdateStarGiftOnchainPrice(ownerCtx, &tg.PaymentsUpdateStarGiftOnchainPriceRequest{Slug: gift.Slug, Amount: 500})
	if err != nil {
		t.Fatalf("updateStarGiftOnchainPrice: %v", err)
	}
	sale, ok := pricePayload.(*tg.PaymentsStarGiftOnchainSalePayload)
	if !ok || len(sale.Payload) == 0 {
		t.Fatalf("sale payload = %#v", pricePayload)
	}
	saleBody, err := cell.FromBOC(sale.Payload)
	if err != nil {
		t.Fatalf("decode sale payload: %v", err)
	}
	if msg, ok, err := ton.ParseGiftV2Body(saleBody); err != nil || !ok || msg.Op != ton.GiftV2SaleCreateOp ||
		msg.Price != 500 || msg.RoyaltyRecipient == nil || msg.RoyaltyRecipient.String() != seller {
		t.Fatalf("sale body not v2 SaleCreate: %+v ok=%v err=%v", msg, ok, err)
	}
	// Apply the listing so the buy check sees a live price.
	if err := chain.ApplyGiftMarket(seller, saleBody); err != nil {
		t.Fatalf("apply sale: %v", err)
	}

	// Buy builds a v2 SaleBuy body naming the buyer as recipient.
	buyPayload, err := r.onPaymentsBuyStarGiftOnchain(buyerCtx, &tg.PaymentsBuyStarGiftOnchainRequest{Slug: gift.Slug, ExpectedAmount: 500})
	if err != nil {
		t.Fatalf("buyStarGiftOnchain: %v", err)
	}
	fixed, ok := buyPayload.(*tg.PaymentsStarGiftOnchainFixedSalePayload)
	if !ok || len(fixed.Messages) != 1 {
		t.Fatalf("buy payload = %#v", buyPayload)
	}
	buyBody, err := cell.FromBOC(fixed.Messages[0].Body)
	if err != nil {
		t.Fatalf("decode buy payload: %v", err)
	}
	if msg, ok, err := ton.ParseGiftV2Body(buyBody); err != nil || !ok || msg.Op != ton.GiftV2SaleBuyOp ||
		msg.ExpectedPrice != 500 || msg.Recipient == nil || msg.Recipient.String() != buyer {
		t.Fatalf("buy body not v2 SaleBuy: %+v ok=%v err=%v", msg, ok, err)
	}

	// The offer tx carries a v2 OfferCreate body with the buyer as recipient.
	offerPayload, err := r.onPaymentsSendStarGiftOnchainOffer(buyerCtx, &tg.PaymentsSendStarGiftOnchainOfferRequest{Slug: gift.Slug, Amount: 400, Duration: 3600, RandomID: 555})
	if err != nil {
		t.Fatalf("sendStarGiftOnchainOffer: %v", err)
	}
	offerTx, ok := offerPayload.(*tg.PaymentsStarGiftOnchainOfferTx)
	if !ok || offerTx.OfferID != 555 {
		t.Fatalf("offer tx = %#v", offerPayload)
	}
	offerBody, err := cell.FromBOC(offerTx.Message.Body)
	if err != nil {
		t.Fatalf("decode offer payload: %v", err)
	}
	if msg, ok, err := ton.ParseGiftV2Body(offerBody); err != nil || !ok || msg.Op != ton.GiftV2OfferCreateOp ||
		msg.Amount != 400 || msg.OfferID != 555 || msg.Recipient == nil || msg.Recipient.String() != buyer {
		t.Fatalf("offer body not v2 OfferCreate: %+v ok=%v err=%v", msg, ok, err)
	}
}
