package ton

import (
	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tvm/cell"
)

// Gift-marketplace ABI v2 (docs/ton-abi-v2.md).
//
// One escrow contract hosts listings (escrowed NFTs) and offers (escrowed TON).
// Every body is op:uint32 | query_id:uint64 | .... The opcode prefix (0x4756,
// "GV") is disjoint from the legacy v1 prefix (0x474d, "GM"), so a parser can
// tell the two versions apart from the body alone.
const (
	// GiftV2SaleCreateOp lists an item; it is the forward payload of the
	// TEP-62 transfer that escrows the item.
	GiftV2SaleCreateOp uint32 = 0x47560001
	// GiftV2SaleChangePriceOp changes an active listing's price.
	GiftV2SaleChangePriceOp uint32 = 0x47560002
	// GiftV2SaleCancelOp delists an active listing.
	GiftV2SaleCancelOp uint32 = 0x47560003
	// GiftV2SaleBuyOp buys a listed item.
	GiftV2SaleBuyOp uint32 = 0x47560004
	// GiftV2OfferCreateOp escrows an offer's funds.
	GiftV2OfferCreateOp uint32 = 0x47560005
	// GiftV2OfferAcceptOp accepts an offer (item owner).
	GiftV2OfferAcceptOp uint32 = 0x47560006
	// GiftV2OfferDeclineOp declines an offer (item owner).
	GiftV2OfferDeclineOp uint32 = 0x47560007
	// GiftV2OfferCancelOp refunds an offer (buyer).
	GiftV2OfferCancelOp uint32 = 0x47560008
	// GiftV2OfferExpireOp is the external, permissionless refund after expiry.
	GiftV2OfferExpireOp uint32 = 0x47560009
)

// SaleCreateModeFixed is the mode bit meaning "fixed price"; when clear the
// listing is open to offers only.
const SaleCreateModeFixed uint8 = 1

// GiftV2Message is a decoded v2 marketplace body. ok=false from
// ParseGiftV2Body means the body is not a v2 opcode.
type GiftV2Message struct {
	Op               uint32
	QueryID          uint64
	Item             *address.Address
	Seller           *address.Address
	Price            int64
	RoyaltyBps       uint16
	RoyaltyRecipient *address.Address
	OfferMin         int64
	ExpiresAt        uint32
	Mode             uint8
	Amount           int64
	FineBps          uint16
	Recipient        *address.Address
	OfferID          uint64
	FeeRecipient     *address.Address
	ExpectedPrice    int64
}

// BuildGiftV2SaleCreateBody assembles the listing body. It is attached as the
// forward payload of the TEP-62 transfer that escrows the item, so the sender is
// the NFT contract; the body therefore names the seller explicitly.
func BuildGiftV2SaleCreateBody(queryID uint64, item, seller, royaltyRecipient *address.Address, price int64, royaltyBps uint16, offerMin int64, expiresAt uint32, mode uint8) (*cell.Cell, error) {
	if item == nil || seller == nil || royaltyRecipient == nil || price < 0 || offerMin < 0 {
		return nil, ErrGiftMarketInputInvalid
	}
	royalty := cell.BeginCell().
		MustStoreAddr(royaltyRecipient).
		MustStoreUInt(uint64(royaltyBps), 16).
		EndCell()
	return cell.BeginCell().
		MustStoreUInt(uint64(GiftV2SaleCreateOp), 32).
		MustStoreUInt(queryID, 64).
		MustStoreAddr(item).
		MustStoreAddr(seller).
		MustStoreCoins(uint64(price)).
		MustStoreCoins(uint64(offerMin)).
		MustStoreUInt(uint64(expiresAt), 32).
		MustStoreUInt(uint64(mode), 8).
		MustStoreRef(royalty).
		EndCell(), nil
}

// BuildGiftV2SaleChangePriceBody assembles the change-price body.
func BuildGiftV2SaleChangePriceBody(queryID uint64, item *address.Address, price int64) (*cell.Cell, error) {
	if item == nil || price < 0 {
		return nil, ErrGiftMarketInputInvalid
	}
	return cell.BeginCell().
		MustStoreUInt(uint64(GiftV2SaleChangePriceOp), 32).
		MustStoreUInt(queryID, 64).
		MustStoreAddr(item).
		MustStoreCoins(uint64(price)).
		EndCell(), nil
}

// BuildGiftV2SaleCancelBody assembles the delist body.
func BuildGiftV2SaleCancelBody(queryID uint64, item, feeRecipient *address.Address) (*cell.Cell, error) {
	if item == nil || feeRecipient == nil {
		return nil, ErrGiftMarketInputInvalid
	}
	return cell.BeginCell().
		MustStoreUInt(uint64(GiftV2SaleCancelOp), 32).
		MustStoreUInt(queryID, 64).
		MustStoreAddr(item).
		MustStoreAddr(feeRecipient).
		EndCell(), nil
}

// BuildGiftV2SaleBuyBody assembles the buy body; recipient receives the item.
func BuildGiftV2SaleBuyBody(queryID uint64, item, recipient *address.Address, expectedPrice int64) (*cell.Cell, error) {
	if item == nil || recipient == nil || expectedPrice < 0 {
		return nil, ErrGiftMarketInputInvalid
	}
	return cell.BeginCell().
		MustStoreUInt(uint64(GiftV2SaleBuyOp), 32).
		MustStoreUInt(queryID, 64).
		MustStoreAddr(item).
		MustStoreCoins(uint64(expectedPrice)).
		MustStoreAddr(recipient).
		EndCell(), nil
}

// BuildGiftV2OfferCreateBody assembles the offer-funding body. offerID is the
// caller's Layer 234 random_id; recipient receives the item on acceptance.
func BuildGiftV2OfferCreateBody(queryID uint64, item, recipient *address.Address, amount int64, expiresAt uint32, fineBps uint16, offerID uint64) (*cell.Cell, error) {
	if item == nil || recipient == nil || amount <= 0 || expiresAt == 0 || offerID == 0 {
		return nil, ErrGiftMarketInputInvalid
	}
	return cell.BeginCell().
		MustStoreUInt(uint64(GiftV2OfferCreateOp), 32).
		MustStoreUInt(queryID, 64).
		MustStoreAddr(item).
		MustStoreCoins(uint64(amount)).
		MustStoreUInt(uint64(expiresAt), 32).
		MustStoreUInt(uint64(fineBps), 16).
		MustStoreAddr(recipient).
		MustStoreUInt(offerID, 64).
		EndCell(), nil
}

// BuildGiftV2OfferActionBody assembles a decline/expire body, which carry only
// the item and the offer id.
func BuildGiftV2OfferActionBody(op uint32, queryID uint64, item *address.Address, offerID uint64) (*cell.Cell, error) {
	switch op {
	case GiftV2OfferDeclineOp, GiftV2OfferExpireOp:
	default:
		return nil, ErrGiftMarketInputInvalid
	}
	if item == nil || offerID == 0 {
		return nil, ErrGiftMarketInputInvalid
	}
	return cell.BeginCell().
		MustStoreUInt(uint64(op), 32).
		MustStoreUInt(queryID, 64).
		MustStoreAddr(item).
		MustStoreUInt(offerID, 64).
		EndCell(), nil
}

// BuildGiftV2OfferAcceptBody assembles the acceptance body. It is the forward
// payload of the TEP-62 transfer that moves the item to the offer, so the sender
// is the item contract and the body names the seller explicitly.
func BuildGiftV2OfferAcceptBody(queryID uint64, item, seller *address.Address, offerID uint64) (*cell.Cell, error) {
	if item == nil || seller == nil || offerID == 0 {
		return nil, ErrGiftMarketInputInvalid
	}
	return cell.BeginCell().
		MustStoreUInt(uint64(GiftV2OfferAcceptOp), 32).
		MustStoreUInt(queryID, 64).
		MustStoreAddr(item).
		MustStoreAddr(seller).
		MustStoreUInt(offerID, 64).
		EndCell(), nil
}

// BuildGiftV2OfferCancelBody assembles the buyer's cancellation body.
func BuildGiftV2OfferCancelBody(queryID uint64, item, feeRecipient *address.Address, offerID uint64) (*cell.Cell, error) {
	if item == nil || feeRecipient == nil || offerID == 0 {
		return nil, ErrGiftMarketInputInvalid
	}
	return cell.BeginCell().
		MustStoreUInt(uint64(GiftV2OfferCancelOp), 32).
		MustStoreUInt(queryID, 64).
		MustStoreAddr(item).
		MustStoreUInt(offerID, 64).
		MustStoreAddr(feeRecipient).
		EndCell(), nil
}

// ParseGiftV2Body decodes a v2 marketplace body. ok=false means the opcode is
// not a v2 opcode (so, by the disjoint-prefix rule, the body is not v2).
func ParseGiftV2Body(body *cell.Cell) (GiftV2Message, bool, error) {
	if body == nil {
		return GiftV2Message{}, false, nil
	}
	p, err := body.BeginParse()
	if err != nil {
		return GiftV2Message{}, false, err
	}
	rawOp, err := p.LoadUInt(32)
	if err != nil {
		return GiftV2Message{}, false, nil
	}
	msg := GiftV2Message{Op: uint32(rawOp)}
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
	loadOfferID := func() error {
		id, err := p.LoadUInt(64)
		if err != nil {
			return err
		}
		msg.OfferID = id
		return nil
	}
	switch msg.Op {
	case GiftV2SaleCreateOp:
		if err := loadQuery(); err != nil {
			return GiftV2Message{}, false, err
		}
		if err := loadItem(); err != nil {
			return GiftV2Message{}, false, err
		}
		seller, err := p.LoadAddr()
		if err != nil {
			return GiftV2Message{}, false, err
		}
		price, err := p.LoadCoins()
		if err != nil {
			return GiftV2Message{}, false, err
		}
		offerMin, err := p.LoadCoins()
		if err != nil {
			return GiftV2Message{}, false, err
		}
		expires, err := p.LoadUInt(32)
		if err != nil {
			return GiftV2Message{}, false, err
		}
		mode, err := p.LoadUInt(8)
		if err != nil {
			return GiftV2Message{}, false, err
		}
		royaltyCell, err := p.LoadRefCell()
		if err != nil {
			return GiftV2Message{}, false, err
		}
		royaltyParser, err := royaltyCell.BeginParse()
		if err != nil {
			return GiftV2Message{}, false, err
		}
		royaltyRecipient, err := royaltyParser.LoadAddr()
		if err != nil {
			return GiftV2Message{}, false, err
		}
		bps, err := royaltyParser.LoadUInt(16)
		if err != nil {
			return GiftV2Message{}, false, err
		}
		msg.Seller = seller
		msg.Price = int64(price)
		msg.OfferMin = int64(offerMin)
		msg.ExpiresAt = uint32(expires)
		msg.Mode = uint8(mode)
		msg.RoyaltyRecipient = royaltyRecipient
		msg.RoyaltyBps = uint16(bps)
	case GiftV2SaleChangePriceOp:
		if err := loadQuery(); err != nil {
			return GiftV2Message{}, false, err
		}
		if err := loadItem(); err != nil {
			return GiftV2Message{}, false, err
		}
		price, err := p.LoadCoins()
		if err != nil {
			return GiftV2Message{}, false, err
		}
		msg.Price = int64(price)
	case GiftV2SaleCancelOp:
		if err := loadQuery(); err != nil {
			return GiftV2Message{}, false, err
		}
		if err := loadItem(); err != nil {
			return GiftV2Message{}, false, err
		}
		fee, err := p.LoadAddr()
		if err != nil {
			return GiftV2Message{}, false, err
		}
		msg.FeeRecipient = fee
	case GiftV2SaleBuyOp:
		if err := loadQuery(); err != nil {
			return GiftV2Message{}, false, err
		}
		if err := loadItem(); err != nil {
			return GiftV2Message{}, false, err
		}
		price, err := p.LoadCoins()
		if err != nil {
			return GiftV2Message{}, false, err
		}
		recipient, err := p.LoadAddr()
		if err != nil {
			return GiftV2Message{}, false, err
		}
		msg.ExpectedPrice = int64(price)
		msg.Recipient = recipient
	case GiftV2OfferCreateOp:
		if err := loadQuery(); err != nil {
			return GiftV2Message{}, false, err
		}
		if err := loadItem(); err != nil {
			return GiftV2Message{}, false, err
		}
		amount, err := p.LoadCoins()
		if err != nil {
			return GiftV2Message{}, false, err
		}
		expires, err := p.LoadUInt(32)
		if err != nil {
			return GiftV2Message{}, false, err
		}
		bps, err := p.LoadUInt(16)
		if err != nil {
			return GiftV2Message{}, false, err
		}
		recipient, err := p.LoadAddr()
		if err != nil {
			return GiftV2Message{}, false, err
		}
		id, err := p.LoadUInt(64)
		if err != nil {
			return GiftV2Message{}, false, err
		}
		msg.Amount = int64(amount)
		msg.ExpiresAt = uint32(expires)
		msg.FineBps = uint16(bps)
		msg.Recipient = recipient
		msg.OfferID = id
	case GiftV2OfferAcceptOp:
		if err := loadQuery(); err != nil {
			return GiftV2Message{}, false, err
		}
		if err := loadItem(); err != nil {
			return GiftV2Message{}, false, err
		}
		seller, err := p.LoadAddr()
		if err != nil {
			return GiftV2Message{}, false, err
		}
		if err := loadOfferID(); err != nil {
			return GiftV2Message{}, false, err
		}
		msg.Seller = seller
	case GiftV2OfferDeclineOp, GiftV2OfferExpireOp:
		if err := loadQuery(); err != nil {
			return GiftV2Message{}, false, err
		}
		if err := loadItem(); err != nil {
			return GiftV2Message{}, false, err
		}
		if err := loadOfferID(); err != nil {
			return GiftV2Message{}, false, err
		}
	case GiftV2OfferCancelOp:
		if err := loadQuery(); err != nil {
			return GiftV2Message{}, false, err
		}
		if err := loadItem(); err != nil {
			return GiftV2Message{}, false, err
		}
		if err := loadOfferID(); err != nil {
			return GiftV2Message{}, false, err
		}
		fee, err := p.LoadAddr()
		if err != nil {
			return GiftV2Message{}, false, err
		}
		msg.FeeRecipient = fee
	default:
		return GiftV2Message{}, false, nil
	}
	return msg, true, nil
}
