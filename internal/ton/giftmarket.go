package ton

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tvm/cell"
)

// Gift-market boundary for the Layer 234 on-chain collectible-gift marketplace
// (payments.*StarGiftOnchain*, starGiftUnique.onchain_sale/fixed_sale/...).
//
// Telegram runs its own closed marketplace contracts; a self-hosted telesrv
// cannot produce bodies that contract understands. So this file declares
// telesrv's *own* marketplace ABI — a single marketplace contract that escrows
// listed items and holds offers — exactly the way auction.go declares the name
// auction contract. The offline simulator applies these bodies fully; the real
// client reads listings/offers from a configured marketplace and refuses the
// deployment-specific writes, like NFTChain.
var (
	// ErrGiftMarketNotFound reports a missing listing or offer.
	ErrGiftMarketNotFound = errors.New("ton gift market not found")
	// ErrGiftMarketInputInvalid reports a malformed marketplace request.
	ErrGiftMarketInputInvalid = errors.New("ton gift market input invalid")
	// ErrGiftMarketDisabled reports that no marketplace contract is configured.
	ErrGiftMarketDisabled = errors.New("ton gift market not configured")
)

// Legacy gift-market ABI v1. Every constant, builder and parser in this block
// is frozen: already-deployed contracts speak it and cannot be changed. New
// deployments use the v2 bodies in giftmarket_v2.go (docs/ton-abi-v2.md).
//
// Deprecated: use the GiftV2* build/parse functions for new contracts.
//
// Each body is op(32) || query_id(64) || item(addr) || ...
const (
	// GiftMarketListOp lists an item at a fixed price.
	GiftMarketListOp uint32 = 0x474d4c53 // "GMLS"
	// GiftMarketUpdatePriceOp changes a listing's price.
	GiftMarketUpdatePriceOp uint32 = 0x474d5550 // "GMUP"
	// GiftMarketCancelSaleOp delists an item.
	GiftMarketCancelSaleOp uint32 = 0x474d434e // "GMCN"
	// GiftMarketBuyOp buys a listed item.
	GiftMarketBuyOp uint32 = 0x474d4259 // "GMBY"
	// GiftMarketOfferOp places an offer on an item.
	GiftMarketOfferOp uint32 = 0x474d4f46 // "GMOF"
	// GiftMarketAcceptOfferOp accepts an offer (seller side).
	GiftMarketAcceptOfferOp uint32 = 0x474d4f41 // "GMOA"
	// GiftMarketDeclineOfferOp declines an offer (seller side).
	GiftMarketDeclineOfferOp uint32 = 0x474d4f44 // "GMOD"
	// GiftMarketCancelOfferOp cancels an offer (buyer side).
	GiftMarketCancelOfferOp uint32 = 0x474d4f43 // "GMOC"
)

// GiftOfferState is a marketplace offer's lifecycle state.
type GiftOfferState string

const (
	GiftOfferPending   GiftOfferState = "pending"
	GiftOfferAccepted  GiftOfferState = "accepted"
	GiftOfferDeclined  GiftOfferState = "declined"
	GiftOfferCancelled GiftOfferState = "cancelled"
	GiftOfferExpired   GiftOfferState = "expired"
)

// GiftSale is one item's on-chain sale state as the marketplace sees it.
type GiftSale struct {
	// ItemAddress is the NFT item contract address.
	ItemAddress string
	// SaleAddress is the marketplace contract hosting the listing.
	SaleAddress string
	// Owner is the seller's address.
	Owner string
	// Price is the fixed sale price in nanoton. Zero means "open to offers only".
	Price int64
	// Fixed reports a fixed-price sale (vs an offer-only listing).
	Fixed bool
	// FeeBps is the marketplace fee in basis points.
	FeeBps int
	// OfferMinAmount is the minimum accepted offer in nanoton (0 = any).
	OfferMinAmount int64
	// Listed reports whether the item is currently listed.
	Listed bool
}

// GiftOffer is one offer on an item.
type GiftOffer struct {
	OfferID int64
	// ItemAddress is the NFT item contract address.
	ItemAddress string
	// OfferAddress is the marketplace contract holding the offer escrow.
	OfferAddress string
	// Buyer is the offerer's address.
	Buyer string
	// Recipient is the address that receives the item on acceptance. Empty
	// means the buyer; v2 offer bodies carry it explicitly.
	Recipient string
	// Amount is the offered price in nanoton.
	Amount int64
	// ExpiresAt is the offer expiry in unix seconds.
	ExpiresAt int64
	// State is the lifecycle state.
	State GiftOfferState
	// Fine is the cancellation fine in nanoton (0 = none).
	Fine int64
}

// GiftSaleRequest lists an item for sale.
type GiftSaleRequest struct {
	ItemAddress    string
	Owner          string
	Price          int64
	Fixed          bool
	FeeBps         int
	OfferMinAmount int64
}

// GiftOfferRequest places an offer.
type GiftOfferRequest struct {
	ItemAddress string
	Buyer       string
	Amount      int64
	ExpiresAt   time.Time
}

// GiftMarketChain is implemented by chains that host the gift marketplace. Read
// methods let the RPC project starGiftUnique's on-chain fields and resolve an
// offer by id; the pure Build*Body helpers below produce the Layer 234 payloads
// regardless of which chain is wired.
type GiftMarketChain interface {
	// GiftMarketAddress is the marketplace contract address, or empty when no
	// marketplace is configured.
	GiftMarketAddress() string
	// GiftMarketABI is the message set the configured marketplace speaks. The
	// default (unset) is ABIV1.
	GiftMarketABI() ABIVersion
	// GiftSale returns one item's listing, found=false when not listed.
	GiftSale(ctx context.Context, itemAddress string) (GiftSale, bool, error)
	// GiftOffer returns one offer by id, found=false when unknown.
	GiftOffer(ctx context.Context, offerID int64) (GiftOffer, bool, error)
	// GiftOffers pages an item's offers (newest first).
	GiftOffers(ctx context.Context, itemAddress string, limit int) ([]GiftOffer, error)
}

// BuildGiftSaleListBody assembles the list-for-sale body sent to the marketplace
// (the transfer also moves the item into escrow).
func BuildGiftSaleListBody(queryID uint64, item *address.Address, price int64, fixed bool) (*cell.Cell, error) {
	if item == nil || price < 0 {
		return nil, ErrGiftMarketInputInvalid
	}
	b := cell.BeginCell().
		MustStoreUInt(uint64(GiftMarketListOp), 32).
		MustStoreUInt(queryID, 64).
		MustStoreAddr(item).
		MustStoreCoins(uint64(price))
	if fixed {
		b.MustStoreUInt(1, 1)
	} else {
		b.MustStoreUInt(0, 1)
	}
	return b.EndCell(), nil
}

// BuildGiftSaleUpdatePriceBody assembles the change-price body.
func BuildGiftSaleUpdatePriceBody(queryID uint64, item *address.Address, price int64) (*cell.Cell, error) {
	if item == nil || price < 0 {
		return nil, ErrGiftMarketInputInvalid
	}
	return cell.BeginCell().
		MustStoreUInt(uint64(GiftMarketUpdatePriceOp), 32).
		MustStoreUInt(queryID, 64).
		MustStoreAddr(item).
		MustStoreCoins(uint64(price)).
		EndCell(), nil
}

// BuildGiftSaleCancelBody assembles the delist body.
func BuildGiftSaleCancelBody(queryID uint64, item *address.Address) (*cell.Cell, error) {
	if item == nil {
		return nil, ErrGiftMarketInputInvalid
	}
	return cell.BeginCell().
		MustStoreUInt(uint64(GiftMarketCancelSaleOp), 32).
		MustStoreUInt(queryID, 64).
		MustStoreAddr(item).
		EndCell(), nil
}

// BuildGiftBuyBody assembles the buy body for a listed item.
func BuildGiftBuyBody(queryID uint64, item *address.Address, expectedPrice int64) (*cell.Cell, error) {
	if item == nil || expectedPrice < 0 {
		return nil, ErrGiftMarketInputInvalid
	}
	return cell.BeginCell().
		MustStoreUInt(uint64(GiftMarketBuyOp), 32).
		MustStoreUInt(queryID, 64).
		MustStoreAddr(item).
		MustStoreCoins(uint64(expectedPrice)).
		EndCell(), nil
}

// BuildGiftOfferBody assembles the place-offer body. offerID is the caller's
// deterministic id (the Layer 234 random_id), so both the payload and the
// contract agree on it before the message is sent.
func BuildGiftOfferBody(queryID uint64, item *address.Address, amount int64, duration uint32, offerID int64) (*cell.Cell, error) {
	if item == nil || amount <= 0 || duration == 0 || offerID <= 0 {
		return nil, ErrGiftMarketInputInvalid
	}
	return cell.BeginCell().
		MustStoreUInt(uint64(GiftMarketOfferOp), 32).
		MustStoreUInt(queryID, 64).
		MustStoreAddr(item).
		MustStoreCoins(uint64(amount)).
		MustStoreUInt(uint64(duration), 32).
		MustStoreUInt(uint64(offerID), 64).
		EndCell(), nil
}

// BuildGiftOfferActionBody assembles an accept/decline/cancel offer body.
func BuildGiftOfferActionBody(op uint32, queryID uint64, item *address.Address, offerID int64) (*cell.Cell, error) {
	switch op {
	case GiftMarketAcceptOfferOp, GiftMarketDeclineOfferOp, GiftMarketCancelOfferOp:
	default:
		return nil, ErrGiftMarketInputInvalid
	}
	if item == nil || offerID <= 0 {
		return nil, ErrGiftMarketInputInvalid
	}
	return cell.BeginCell().
		MustStoreUInt(uint64(op), 32).
		MustStoreUInt(queryID, 64).
		MustStoreAddr(item).
		MustStoreUInt(uint64(offerID), 64).
		EndCell(), nil
}

// GiftMarketMessage is a decoded marketplace body. ok=false (from
// ParseGiftMarketBody) means the body is not a gift-market opcode.
type GiftMarketMessage struct {
	Op            uint32
	QueryID       uint64
	Item          *address.Address
	Price         int64
	Fixed         bool
	Amount        int64
	Duration      uint32
	OfferID       int64
	ExpectedPrice int64
}

// ParseGiftMarketBody decodes a marketplace body.
func ParseGiftMarketBody(body *cell.Cell) (GiftMarketMessage, bool, error) {
	if body == nil {
		return GiftMarketMessage{}, false, nil
	}
	p, err := body.BeginParse()
	if err != nil {
		return GiftMarketMessage{}, false, err
	}
	rawOp, err := p.LoadUInt(32)
	if err != nil {
		return GiftMarketMessage{}, false, nil
	}
	msg := GiftMarketMessage{Op: uint32(rawOp)}
	loadQuery := func() error {
		q, err := p.LoadUInt(64)
		if err != nil {
			return err
		}
		msg.QueryID = q
		return nil
	}
	loadItem := func() error {
		item, err := p.LoadAddr()
		if err != nil {
			return err
		}
		msg.Item = item
		return nil
	}
	switch msg.Op {
	case GiftMarketListOp:
		if err := loadQuery(); err != nil {
			return GiftMarketMessage{}, false, err
		}
		if err := loadItem(); err != nil {
			return GiftMarketMessage{}, false, err
		}
		price, err := p.LoadCoins()
		if err != nil {
			return GiftMarketMessage{}, false, err
		}
		fixed, err := p.LoadUInt(1)
		if err != nil {
			return GiftMarketMessage{}, false, err
		}
		msg.Price = int64(price)
		msg.Fixed = fixed == 1
	case GiftMarketUpdatePriceOp:
		if err := loadQuery(); err != nil {
			return GiftMarketMessage{}, false, err
		}
		if err := loadItem(); err != nil {
			return GiftMarketMessage{}, false, err
		}
		price, err := p.LoadCoins()
		if err != nil {
			return GiftMarketMessage{}, false, err
		}
		msg.Price = int64(price)
	case GiftMarketCancelSaleOp:
		if err := loadQuery(); err != nil {
			return GiftMarketMessage{}, false, err
		}
		if err := loadItem(); err != nil {
			return GiftMarketMessage{}, false, err
		}
	case GiftMarketBuyOp:
		if err := loadQuery(); err != nil {
			return GiftMarketMessage{}, false, err
		}
		if err := loadItem(); err != nil {
			return GiftMarketMessage{}, false, err
		}
		price, err := p.LoadCoins()
		if err != nil {
			return GiftMarketMessage{}, false, err
		}
		msg.ExpectedPrice = int64(price)
	case GiftMarketOfferOp:
		if err := loadQuery(); err != nil {
			return GiftMarketMessage{}, false, err
		}
		if err := loadItem(); err != nil {
			return GiftMarketMessage{}, false, err
		}
		amount, err := p.LoadCoins()
		if err != nil {
			return GiftMarketMessage{}, false, err
		}
		duration, err := p.LoadUInt(32)
		if err != nil {
			return GiftMarketMessage{}, false, err
		}
		offerID, err := p.LoadUInt(64)
		if err != nil {
			return GiftMarketMessage{}, false, err
		}
		msg.Amount = int64(amount)
		msg.Duration = uint32(duration)
		msg.OfferID = int64(offerID)
	case GiftMarketAcceptOfferOp, GiftMarketDeclineOfferOp, GiftMarketCancelOfferOp:
		if err := loadQuery(); err != nil {
			return GiftMarketMessage{}, false, err
		}
		if err := loadItem(); err != nil {
			return GiftMarketMessage{}, false, err
		}
		offerID, err := p.LoadUInt(64)
		if err != nil {
			return GiftMarketMessage{}, false, err
		}
		msg.OfferID = int64(offerID)
	default:
		return GiftMarketMessage{}, false, nil
	}
	return msg, true, nil
}

// String renders a decoded body without leaking chain internals.
func (m GiftMarketMessage) String() string {
	return fmt.Sprintf("gift-market op=%#x item=%v price=%d amount=%d offer=%d", m.Op, m.Item, m.Price, m.Amount, m.OfferID)
}
