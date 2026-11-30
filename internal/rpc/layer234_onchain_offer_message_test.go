package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"go.uber.org/zap/zaptest"

	"telesrv/internal/domain"
	"telesrv/internal/ton"
	"telesrv/internal/ton/offline"
)

// onchainOfferService answers UniqueBySlug and records the on-chain offer
// service-message send/resolve.
type onchainOfferService struct {
	GiftsService
	unique        domain.UniqueStarGift
	sent          bool
	sendReq       domain.StarGiftOfferRequest
	resolveResult domain.StarGiftOfferResult
	resolveFound  bool
}

func (s *onchainOfferService) UniqueBySlug(_ context.Context, slug string) (domain.UniqueStarGift, bool, error) {
	if slug == s.unique.Slug {
		return s.unique, true, nil
	}
	return domain.UniqueStarGift{}, false, nil
}

func (s *onchainOfferService) SendOnchainOffer(_ context.Context, req domain.StarGiftOfferRequest) (domain.StarGiftOfferResult, error) {
	s.sent = true
	s.sendReq = req
	return domain.StarGiftOfferResult{}, nil
}

func (s *onchainOfferService) ResolveOnchainOffer(_ context.Context, _ domain.StarGiftResolveOfferRequest) (domain.StarGiftOfferResult, error) {
	if s.resolveFound {
		return s.resolveResult, nil
	}
	return domain.StarGiftOfferResult{}, domain.ErrStarGiftOfferExpired
}

// sendStarGiftOnchainOffer announces a service message (so offer_msg_id is a real
// message id) and accept resolves the offer by that id.
func TestLayer234OnchainOfferServiceMessage(t *testing.T) {
	ctx := WithUserID(context.Background(), 8001)
	market := testAddr(3)
	seller := testAddr(1)

	chain := offline.New(ton.NetworkTestnet)
	chain.SetGiftMarketAddress(market)
	item, err := chain.MintNFT(ctx, ton.NFTMintRequest{Collection: testAddr(9), Index: 1, Owner: seller})
	if err != nil {
		t.Fatalf("mint nft: %v", err)
	}
	gift := domain.UniqueStarGift{
		Slug: "offer-owl", GiftAddress: item.Address, OwnerAddress: seller,
		Owner: domain.Peer{Type: domain.PeerTypeUser, ID: 8002},
	}
	svc := &onchainOfferService{unique: gift}
	r := New(Config{}, Deps{
		Gifts:      svc,
		GiftMarket: chain,
		Wallet:     &onchainWallet{links: []domain.WalletLink{{UserID: 8002, Address: seller}}},
	}, zaptest.NewLogger(t), clock.System)

	result, err := r.onPaymentsSendStarGiftOnchainOffer(ctx, &tg.PaymentsSendStarGiftOnchainOfferRequest{
		Slug: gift.Slug, Amount: 400, Duration: 3600, RandomID: 909,
	})
	if err != nil {
		t.Fatalf("sendStarGiftOnchainOffer: %v", err)
	}
	if _, ok := result.(*tg.PaymentsStarGiftOnchainOfferTx); !ok {
		t.Fatalf("result = %T, want OfferTx", result)
	}
	if !svc.sent || svc.sendReq.Owner.ID != 8002 || svc.sendReq.OfferID != 909 || svc.sendReq.OfferAddress != market {
		t.Fatalf("offer service message request = %+v sent=%v", svc.sendReq, svc.sent)
	}

	// Accept resolves by the offer's message id through the store (the marketplace
	// has no offer 42, so success proves the store path was used).
	svc.resolveResult = domain.StarGiftOfferResult{Offer: domain.StarGiftOffer{
		Gift: gift, OfferID: 42, RandomID: 42, BuyerUserID: 8001,
		Owner: domain.Peer{Type: domain.PeerTypeUser, ID: 8002},
	}}
	svc.resolveFound = true
	accepted, err := r.onPaymentsGiftOfferAction(WithUserID(context.Background(), 8002), ton.GiftMarketAcceptOfferOp, 42)
	if err != nil {
		t.Fatalf("accept on-chain offer: %v", err)
	}
	tx, ok := accepted.(*tg.PaymentsStarGiftOnchainOfferTx)
	if !ok || tx.OfferID != 42 || len(tx.Message.Body) == 0 {
		t.Fatalf("accept tx = %#v", accepted)
	}

	// Only the seller may accept or decline; only the buyer may cancel.
	if _, err := r.onPaymentsGiftOfferAction(WithUserID(context.Background(), 8001), ton.GiftMarketAcceptOfferOp, 42); !tgerr.Is(err, "STARGIFT_OWNER_INVALID") {
		t.Fatalf("buyer accept err = %v, want STARGIFT_OWNER_INVALID", err)
	}
	if _, err := r.onPaymentsDeclineStarGiftOnchainOffer(WithUserID(context.Background(), 8001), &tg.PaymentsDeclineStarGiftOnchainOfferRequest{OfferMsgID: 42}); !tgerr.Is(err, "STARGIFT_OWNER_INVALID") {
		t.Fatalf("buyer decline err = %v, want STARGIFT_OWNER_INVALID", err)
	}
	if _, err := r.onPaymentsGiftOfferAction(WithUserID(context.Background(), 8002), ton.GiftMarketCancelOfferOp, 42); !tgerr.Is(err, "STARGIFT_OWNER_INVALID") {
		t.Fatalf("seller cancel err = %v, want STARGIFT_OWNER_INVALID", err)
	}
	// The buyer is the one who cancels its own offer.
	cancelled, err := r.onPaymentsGiftOfferAction(WithUserID(context.Background(), 8001), ton.GiftMarketCancelOfferOp, 42)
	if err != nil {
		t.Fatalf("buyer cancel: %v", err)
	}
	if cancelTx, ok := cancelled.(*tg.PaymentsStarGiftOnchainOfferTx); !ok || cancelTx.OfferID != 42 || len(cancelTx.Message.Body) == 0 {
		t.Fatalf("buyer cancel tx = %#v", cancelled)
	}
}

// The on-chain offer service action converts to messageActionStarGiftOnchainOffer.
func TestOnchainOfferServiceActionConversion(t *testing.T) {
	action := &domain.MessageStarGiftOnchainOfferAction{
		Gift:    domain.UniqueStarGift{Slug: "owl", GiftAddress: testAddr(4)},
		OfferID: 7, Amount: 500, FeeBps: 50, ExpiresAt: 1234,
		OfferAddress: testAddr(3), Buyer: true,
	}
	converted, ok := tgMessageActionStarGiftOnchainOffer(action).(*tg.MessageActionStarGiftOnchainOffer)
	if !ok {
		t.Fatalf("conversion = %T, want *tg.MessageActionStarGiftOnchainOffer", tgMessageActionStarGiftOnchainOffer(action))
	}
	if converted.OfferID != 7 || converted.Amount != 500 || converted.FeeBps != 50 || converted.ExpiresAt != 1234 ||
		converted.OfferAddress != testAddr(3) || !converted.Buyer || converted.Gift == nil {
		t.Fatalf("converted = %#v", converted)
	}
}
