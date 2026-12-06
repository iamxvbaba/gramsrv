package ton

import (
	"crypto/sha256"
	"math/big"

	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tvm/cell"
)

// Name-auction ABI v2 (docs/ton-abi-v2.md).
//
// v1 (auction.go) is method-only server bookkeeping with no on-chain messages.
// v2 defines the on-chain escrow auction an auction contract implements, in the
// 0x4757 opcode namespace. The identifier of an auction on chain is the name's
// 256-bit hash, so a body carries it rather than a variable-length string.
const (
	// AuctionV2OpenOp opens an auction for a name.
	AuctionV2OpenOp uint32 = 0x47570101
	// AuctionV2BidOp places a bid.
	AuctionV2BidOp uint32 = 0x47570102
	// AuctionV2SettleOp settles a finished auction.
	AuctionV2SettleOp uint32 = 0x47570103
	// AuctionV2GetOp reads an auction (get-method shape).
	AuctionV2GetOp uint32 = 0x47570201
)

// AuctionNameHash returns the 256-bit on-chain identifier of a name.
func AuctionNameHash(name string) []byte {
	sum := sha256.Sum256([]byte(name))
	return sum[:]
}

// AuctionV2Message is a decoded v2 auction body.
type AuctionV2Message struct {
	Op       uint32
	QueryID  uint64
	NameHash *big.Int
	MinBid   int64
	EndsAt   uint32
	Owner    *address.Address
	Amount   int64
}

// BuildAuctionOpenBody assembles the open-auction body.
func BuildAuctionOpenBody(queryID uint64, nameHash []byte, minBid int64, endsAt uint32, owner *address.Address) (*cell.Cell, error) {
	if len(nameHash) != 32 || minBid < 0 || owner == nil {
		return nil, ErrAuctionInputInvalid
	}
	return cell.BeginCell().
		MustStoreUInt(uint64(AuctionV2OpenOp), 32).
		MustStoreUInt(queryID, 64).
		MustStoreSlice(nameHash, 256).
		MustStoreCoins(uint64(minBid)).
		MustStoreUInt(uint64(endsAt), 32).
		MustStoreAddr(owner).
		EndCell(), nil
}

// BuildAuctionBidBody assembles the bid body for the auction named by nameHash.
func BuildAuctionBidBody(queryID uint64, nameHash []byte, amount int64) (*cell.Cell, error) {
	if len(nameHash) != 32 || amount <= 0 {
		return nil, ErrAuctionInputInvalid
	}
	return cell.BeginCell().
		MustStoreUInt(uint64(AuctionV2BidOp), 32).
		MustStoreUInt(queryID, 64).
		MustStoreSlice(nameHash, 256).
		MustStoreCoins(uint64(amount)).
		EndCell(), nil
}

// BuildAuctionSettleBody assembles the settle body.
func BuildAuctionSettleBody(queryID uint64, nameHash []byte) (*cell.Cell, error) {
	if len(nameHash) != 32 {
		return nil, ErrAuctionInputInvalid
	}
	return cell.BeginCell().
		MustStoreUInt(uint64(AuctionV2SettleOp), 32).
		MustStoreUInt(queryID, 64).
		MustStoreSlice(nameHash, 256).
		EndCell(), nil
}

// ParseAuctionV2Body decodes a v2 auction body. ok=false means the opcode is not
// a v2 auction opcode.
func ParseAuctionV2Body(body *cell.Cell) (AuctionV2Message, bool, error) {
	if body == nil {
		return AuctionV2Message{}, false, nil
	}
	p, err := body.BeginParse()
	if err != nil {
		return AuctionV2Message{}, false, err
	}
	rawOp, err := p.LoadUInt(32)
	if err != nil {
		return AuctionV2Message{}, false, nil
	}
	msg := AuctionV2Message{Op: uint32(rawOp)}
	switch msg.Op {
	case AuctionV2OpenOp, AuctionV2BidOp, AuctionV2SettleOp:
	default:
		return AuctionV2Message{}, false, nil
	}
	queryID, err := p.LoadUInt(64)
	if err != nil {
		return AuctionV2Message{}, false, err
	}
	hash, err := p.LoadBigUInt(256)
	if err != nil {
		return AuctionV2Message{}, false, err
	}
	msg.QueryID = queryID
	msg.NameHash = hash

	switch msg.Op {
	case AuctionV2OpenOp:
		minBid, err := p.LoadCoins()
		if err != nil {
			return AuctionV2Message{}, false, err
		}
		endsAt, err := p.LoadUInt(32)
		if err != nil {
			return AuctionV2Message{}, false, err
		}
		owner, err := p.LoadAddr()
		if err != nil {
			return AuctionV2Message{}, false, err
		}
		msg.MinBid = int64(minBid)
		msg.EndsAt = uint32(endsAt)
		msg.Owner = owner
	case AuctionV2BidOp:
		amount, err := p.LoadCoins()
		if err != nil {
			return AuctionV2Message{}, false, err
		}
		msg.Amount = int64(amount)
	}
	return msg, true, nil
}
