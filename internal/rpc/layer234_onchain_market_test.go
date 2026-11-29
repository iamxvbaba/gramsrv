package rpc

import (
	"bytes"
	"context"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"github.com/xssnick/tonutils-go/address"
	"go.uber.org/zap/zaptest"

	"telesrv/internal/domain"
	"telesrv/internal/ton"
	"telesrv/internal/ton/offline"
)

// onchainGiftService answers UniqueBySlug for one gift; the embedded interface
// covers the rest of GiftsService.
type onchainGiftService struct {
	GiftsService
	unique domain.UniqueStarGift
}

func (s *onchainGiftService) UniqueBySlug(_ context.Context, slug string) (domain.UniqueStarGift, bool, error) {
	if slug == s.unique.Slug {
		return s.unique, true, nil
	}
	return domain.UniqueStarGift{}, false, nil
}

func testAddr(fill byte) string {
	raw := bytes.Repeat([]byte{fill}, 32)
	return address.NewAddress(0, 0, raw).String()
}

// The Layer 234 on-chain gift methods build real marketplace payloads from the
// configured marketplace contract and project the live listing into
// starGiftUnique's on-chain fields.
func TestLayer234OnchainGiftMarketplace(t *testing.T) {
	ctx := WithUserID(context.Background(), 7001)
	market := testAddr(3)
	seller := testAddr(1)

	chain := offline.New(ton.NetworkTestnet)
	chain.SetGiftMarketAddress(market)

	item, err := chain.MintNFT(ctx, ton.NFTMintRequest{Collection: testAddr(9), Index: 1, Owner: seller})
	if err != nil {
		t.Fatalf("mint nft: %v", err)
	}
	gift := domain.UniqueStarGift{Slug: "onchain-owl", GiftAddress: item.Address, OwnerAddress: seller}
	r := New(Config{}, Deps{
		Gifts:      &onchainGiftService{unique: gift},
		GiftMarket: chain,
	}, zaptest.NewLogger(t), clock.System)

	// updateStarGiftOnchainPrice → sale payload with the real body.
	pricePayload, err := r.onPaymentsUpdateStarGiftOnchainPrice(ctx, &tg.PaymentsUpdateStarGiftOnchainPriceRequest{Slug: gift.Slug, Amount: 500})
	if err != nil {
		t.Fatalf("updateStarGiftOnchainPrice: %v", err)
	}
	sale, ok := pricePayload.(*tg.PaymentsStarGiftOnchainSalePayload)
	if !ok || sale.NftAddress != item.Address || sale.Amount != 500 || len(sale.Payload) == 0 {
		t.Fatalf("update price payload = %#v", pricePayload)
	}

	// buyStarGiftOnchain → fixed-sale payload to the marketplace.
	buyPayload, err := r.onPaymentsBuyStarGiftOnchain(ctx, &tg.PaymentsBuyStarGiftOnchainRequest{Slug: gift.Slug, ExpectedAmount: 500})
	if err != nil {
		t.Fatalf("buyStarGiftOnchain: %v", err)
	}
	fixed, ok := buyPayload.(*tg.PaymentsStarGiftOnchainFixedSalePayload)
	if !ok || fixed.SaleAddress != market || len(fixed.Messages) != 1 || fixed.Messages[0].Destination != market || fixed.Messages[0].Value != 500 {
		t.Fatalf("buy payload = %#v", buyPayload)
	}

	// sendStarGiftOnchainOffer → offer tx carrying the offer id.
	offerPayload, err := r.onPaymentsSendStarGiftOnchainOffer(ctx, &tg.PaymentsSendStarGiftOnchainOfferRequest{Slug: gift.Slug, Amount: 400, Duration: 3600, RandomID: 555})
	if err != nil {
		t.Fatalf("sendStarGiftOnchainOffer: %v", err)
	}
	offerTx, ok := offerPayload.(*tg.PaymentsStarGiftOnchainOfferTx)
	if !ok || offerTx.OfferID != 555 || offerTx.OfferAddress != market || len(offerTx.Message.Body) == 0 {
		t.Fatalf("offer tx = %#v", offerPayload)
	}

	// Listing on the marketplace is projected into starGiftUnique.
	itemAddr, err := ton.ParseAddress(item.Address)
	if err != nil {
		t.Fatalf("parse item: %v", err)
	}
	listBody, err := ton.BuildGiftSaleListBody(1, itemAddr, 750, true)
	if err != nil {
		t.Fatalf("build list body: %v", err)
	}
	if err := chain.ApplyGiftMarket(seller, listBody); err != nil {
		t.Fatalf("apply list: %v", err)
	}
	full, err := r.onPaymentsGetUniqueStarGift(ctx, gift.Slug)
	if err != nil {
		t.Fatalf("getUniqueStarGift: %v", err)
	}
	projected, ok := full.Gift.(*tg.StarGiftUnique)
	if !ok || !projected.OnchainSale || !projected.FixedSale {
		t.Fatalf("starGiftUnique on-chain fields = %#v", full.Gift)
	}

	// accept/cancel resolve the offer from the marketplace by id.
	placedTx, err := r.onPaymentsSendStarGiftOnchainOffer(ctx, &tg.PaymentsSendStarGiftOnchainOfferRequest{Slug: gift.Slug, Amount: 400, Duration: 3600, RandomID: 777})
	if err != nil {
		t.Fatalf("send offer for accept: %v", err)
	}
	_ = placedTx
	offerBody, err := ton.BuildGiftOfferBody(2, itemAddr, 400, 3600, 777)
	if err != nil {
		t.Fatalf("build offer body: %v", err)
	}
	if err := chain.ApplyGiftMarket(testAddr(2), offerBody); err != nil {
		t.Fatalf("apply offer: %v", err)
	}
	accepted, err := r.onPaymentsGiftOfferAction(ctx, ton.GiftMarketAcceptOfferOp, 777)
	if err != nil {
		t.Fatalf("accept offer: %v", err)
	}
	acceptedTx, ok := accepted.(*tg.PaymentsStarGiftOnchainOfferTx)
	if !ok || acceptedTx.OfferID != 777 || acceptedTx.OfferAddress != market {
		t.Fatalf("accept tx = %#v", accepted)
	}

	// Without a marketplace everything fails closed.
	noMarket := New(Config{}, Deps{Gifts: &onchainGiftService{unique: gift}}, zaptest.NewLogger(t), clock.System)
	if _, err := noMarket.onPaymentsUpdateStarGiftOnchainPrice(ctx, &tg.PaymentsUpdateStarGiftOnchainPriceRequest{Slug: gift.Slug, Amount: 1}); err == nil {
		t.Fatal("update without a marketplace did not fail closed")
	}
}
