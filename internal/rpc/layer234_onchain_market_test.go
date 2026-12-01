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

// onchainWallet resolves user->address and address->user for the on-chain gift
// tests without pulling in the real wallet service.
type onchainWallet struct {
	WalletService
	links []domain.WalletLink
}

func (w *onchainWallet) Links(_ context.Context, ids []int64) ([]domain.WalletLink, error) {
	out := make([]domain.WalletLink, 0, len(ids))
	for _, id := range ids {
		for _, link := range w.links {
			if link.UserID == id {
				out = append(out, link)
				break
			}
		}
	}
	return out, nil
}

func (w *onchainWallet) UserByAddress(_ context.Context, address string) (int64, bool, error) {
	for _, link := range w.links {
		if link.Address == address {
			return link.UserID, true, nil
		}
	}
	return 0, false, nil
}

// The Layer 234 on-chain gift methods build real marketplace payloads from the
// configured marketplace contract and project the live listing into
// starGiftUnique's on-chain fields.
func TestLayer234OnchainGiftMarketplace(t *testing.T) {
	ownerCtx := WithUserID(context.Background(), 7001)
	buyerCtx := WithUserID(context.Background(), 7002)
	market := testAddr(3)
	seller := testAddr(1)

	chain := offline.New(ton.NetworkTestnet)
	chain.SetGiftMarketAddress(market)

	item, err := chain.MintNFT(ownerCtx, ton.NFTMintRequest{Collection: testAddr(9), Index: 1, Owner: seller})
	if err != nil {
		t.Fatalf("mint nft: %v", err)
	}
	gift := domain.UniqueStarGift{Slug: "onchain-owl", GiftAddress: item.Address, OwnerAddress: seller}
	r := New(Config{}, Deps{
		Gifts:      &onchainGiftService{unique: gift},
		GiftMarket: chain,
		Wallet:     &onchainWallet{links: []domain.WalletLink{{UserID: 7001, Address: seller}, {UserID: 7002, Address: testAddr(2)}}},
	}, zaptest.NewLogger(t), clock.System)

	itemAddr, err := ton.ParseAddress(item.Address)
	if err != nil {
		t.Fatalf("parse item: %v", err)
	}

	// updateStarGiftOnchainPrice is the only listing entry point: with no live
	// listing it builds a fixed-price list body and returns the sale payload.
	pricePayload, err := r.onPaymentsUpdateStarGiftOnchainPrice(ownerCtx, &tg.PaymentsUpdateStarGiftOnchainPriceRequest{Slug: gift.Slug, Amount: 500})
	if err != nil {
		t.Fatalf("updateStarGiftOnchainPrice: %v", err)
	}
	sale, ok := pricePayload.(*tg.PaymentsStarGiftOnchainSalePayload)
	if !ok || sale.NftAddress != item.Address || sale.Amount != 500 || len(sale.Payload) == 0 {
		t.Fatalf("update price payload = %#v", pricePayload)
	}

	// A non-owner cannot list or change the price.
	if _, err := r.onPaymentsUpdateStarGiftOnchainPrice(buyerCtx, &tg.PaymentsUpdateStarGiftOnchainPriceRequest{Slug: gift.Slug, Amount: 500}); err == nil {
		t.Fatal("non-owner update did not fail closed")
	}

	// List the item so buy can verify expected_amount against the live price.
	listBody, err := ton.BuildGiftSaleListBody(1, itemAddr, 500, true)
	if err != nil {
		t.Fatalf("build list body: %v", err)
	}
	if err := chain.ApplyGiftMarket(seller, listBody); err != nil {
		t.Fatalf("apply list: %v", err)
	}

	// buyStarGiftOnchain → fixed-sale payload to the marketplace.
	buyPayload, err := r.onPaymentsBuyStarGiftOnchain(buyerCtx, &tg.PaymentsBuyStarGiftOnchainRequest{Slug: gift.Slug, ExpectedAmount: 500})
	if err != nil {
		t.Fatalf("buyStarGiftOnchain: %v", err)
	}
	fixed, ok := buyPayload.(*tg.PaymentsStarGiftOnchainFixedSalePayload)
	if !ok || fixed.SaleAddress != market || len(fixed.Messages) != 1 || fixed.Messages[0].Destination != market || fixed.Messages[0].Value != 500 {
		t.Fatalf("buy payload = %#v", buyPayload)
	}
	// A mismatched expected_amount is rejected rather than trusting the client.
	if _, err := r.onPaymentsBuyStarGiftOnchain(buyerCtx, &tg.PaymentsBuyStarGiftOnchainRequest{Slug: gift.Slug, ExpectedAmount: 999}); err == nil {
		t.Fatal("mismatched expected_amount did not fail closed")
	}

	// sendStarGiftOnchainOffer → offer tx carrying the offer id.
	offerPayload, err := r.onPaymentsSendStarGiftOnchainOffer(buyerCtx, &tg.PaymentsSendStarGiftOnchainOfferRequest{Slug: gift.Slug, Amount: 400, Duration: 3600, RandomID: 555})
	if err != nil {
		t.Fatalf("sendStarGiftOnchainOffer: %v", err)
	}
	offerTx, ok := offerPayload.(*tg.PaymentsStarGiftOnchainOfferTx)
	if !ok || offerTx.OfferID != 555 || offerTx.OfferAddress != market || len(offerTx.Message.Body) == 0 {
		t.Fatalf("offer tx = %#v", offerPayload)
	}

	// Listing on the marketplace is projected into starGiftUnique.
	full, err := r.onPaymentsGetUniqueStarGift(ownerCtx, gift.Slug)
	if err != nil {
		t.Fatalf("getUniqueStarGift: %v", err)
	}
	projected, ok := full.Gift.(*tg.StarGiftUnique)
	if !ok || !projected.OnchainSale || !projected.FixedSale {
		t.Fatalf("starGiftUnique on-chain fields = %#v", full.Gift)
	}

	// accept/cancel need the offer store to map an offer message id to the offer
	// id; without it the RPC fails closed instead of guessing.
	if _, err := r.onPaymentsGiftOfferAction(ownerCtx, ton.GiftMarketAcceptOfferOp, 777); err == nil {
		t.Fatal("accept without an offer store did not fail closed")
	}

	// Without a marketplace everything fails closed.
	noMarket := New(Config{}, Deps{Gifts: &onchainGiftService{unique: gift}}, zaptest.NewLogger(t), clock.System)
	if _, err := noMarket.onPaymentsUpdateStarGiftOnchainPrice(ownerCtx, &tg.PaymentsUpdateStarGiftOnchainPriceRequest{Slug: gift.Slug, Amount: 1}); err == nil {
		t.Fatal("update without a marketplace did not fail closed")
	}
}
