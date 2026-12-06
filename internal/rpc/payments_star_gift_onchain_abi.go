package rpc

import (
	"context"

	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tvm/cell"

	"telesrv/internal/ton"
)

// Layer 234 marketplace bodies are versioned. The legacy v1 ABI (ton.BuildGift*)
// is frozen; a deployment whose marketplace contract speaks v2 gets the v2
// bodies. The helpers here centralise the choice so the handlers stay
// version-independent. See docs/ton-abi-v2.md.

// giftMarketABI reports the message set the configured marketplace speaks.
func (r *Router) giftMarketABI() ton.ABIVersion {
	if r.deps.GiftMarket == nil {
		return ton.ABIV1
	}
	return r.deps.GiftMarket.GiftMarketABI()
}

// onchainWalletAddress resolves the caller's bound wallet address, if any.
func (r *Router) onchainWalletAddress(ctx context.Context, userID int64) (string, bool) {
	if r.deps.Wallet == nil {
		return "", false
	}
	links, err := r.deps.Wallet.Links(ctx, []int64{userID})
	if err != nil || len(links) == 0 {
		return "", false
	}
	addr := links[0].Address
	if addr == "" {
		return "", false
	}
	if _, err := ton.ParseAddress(addr); err != nil {
		return "", false
	}
	return addr, true
}

func (r *Router) onchainCallerAddress(ctx context.Context, userID int64) (*address.Address, error) {
	raw, ok := r.onchainWalletAddress(ctx, userID)
	if !ok {
		return nil, ton.ErrGiftMarketInputInvalid
	}
	return ton.ParseAddress(raw)
}

func (r *Router) buildGiftMarketBuy(ctx context.Context, userID int64, item *address.Address, expected int64) (*cell.Cell, error) {
	if r.giftMarketABI() != ton.ABIV2 {
		return ton.BuildGiftBuyBody(r.giftMarketQueryID(), item, expected)
	}
	recipient, err := r.onchainCallerAddress(ctx, userID)
	if err != nil {
		return nil, err
	}
	return ton.BuildGiftV2SaleBuyBody(r.giftMarketQueryID(), item, recipient, expected)
}

func (r *Router) buildGiftMarketSaleCreate(ctx context.Context, userID int64, item *address.Address, price int64) (*cell.Cell, error) {
	if r.giftMarketABI() != ton.ABIV2 {
		return ton.BuildGiftSaleListBody(r.giftMarketQueryID(), item, price, true)
	}
	seller, err := r.onchainCallerAddress(ctx, userID)
	if err != nil {
		return nil, err
	}
	// v2 supports royalty and an offer floor; a deployment that has not
	// configured them lists with a zero royalty and no floor. SaleCreate is
	// the NFT transfer's forward payload, so the seller is named in the body.
	return ton.BuildGiftV2SaleCreateBody(r.giftMarketQueryID(), item, seller, seller, price, 0, 0, 0, ton.SaleCreateModeFixed)
}

func (r *Router) buildGiftMarketSaleChangePrice(item *address.Address, price int64) (*cell.Cell, error) {
	if r.giftMarketABI() != ton.ABIV2 {
		return ton.BuildGiftSaleUpdatePriceBody(r.giftMarketQueryID(), item, price)
	}
	return ton.BuildGiftV2SaleChangePriceBody(r.giftMarketQueryID(), item, price)
}

func (r *Router) buildGiftMarketSaleCancel(ctx context.Context, userID int64, item *address.Address) (*cell.Cell, error) {
	if r.giftMarketABI() != ton.ABIV2 {
		return ton.BuildGiftSaleCancelBody(r.giftMarketQueryID(), item)
	}
	seller, err := r.onchainCallerAddress(ctx, userID)
	if err != nil {
		return nil, err
	}
	return ton.BuildGiftV2SaleCancelBody(r.giftMarketQueryID(), item, seller)
}

func (r *Router) buildGiftMarketOfferCreate(ctx context.Context, userID int64, item *address.Address, amount int64, duration uint32, offerID int64) (*cell.Cell, error) {
	if r.giftMarketABI() != ton.ABIV2 {
		return ton.BuildGiftOfferBody(r.giftMarketQueryID(), item, amount, duration, offerID)
	}
	buyer, err := r.onchainCallerAddress(ctx, userID)
	if err != nil {
		return nil, err
	}
	expiresAt := uint32(r.clock.Now().Unix()) + duration
	return ton.BuildGiftV2OfferCreateBody(r.giftMarketQueryID(), item, buyer, amount, expiresAt, 0, uint64(offerID))
}

func (r *Router) buildGiftMarketOfferAction(ctx context.Context, userID int64, op uint32, item *address.Address, offerID int64) (*cell.Cell, error) {
	if r.giftMarketABI() != ton.ABIV2 {
		return ton.BuildGiftOfferActionBody(op, r.giftMarketQueryID(), item, offerID)
	}
	id := uint64(offerID)
	switch op {
	case ton.GiftMarketAcceptOfferOp:
		seller, err := r.onchainCallerAddress(ctx, userID)
		if err != nil {
			return nil, err
		}
		return ton.BuildGiftV2OfferAcceptBody(r.giftMarketQueryID(), item, seller, id)
	case ton.GiftMarketDeclineOfferOp:
		return ton.BuildGiftV2OfferActionBody(ton.GiftV2OfferDeclineOp, r.giftMarketQueryID(), item, id)
	case ton.GiftMarketCancelOfferOp:
		buyer, err := r.onchainCallerAddress(ctx, userID)
		if err != nil {
			return nil, err
		}
		return ton.BuildGiftV2OfferCancelBody(r.giftMarketQueryID(), item, buyer, id)
	default:
		return nil, ton.ErrGiftMarketInputInvalid
	}
}
