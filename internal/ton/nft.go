package ton

import (
	"context"
	"errors"
	"fmt"

	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tvm/cell"
)

// NFT errors shared by the offline and on-chain implementations.
var (
	ErrNFTNotFound     = errors.New("ton nft not found")
	ErrNFTNotOwned     = errors.New("ton nft not owned by sender")
	ErrNFTInputInvalid = errors.New("ton nft input invalid")
	// ErrNFTEnumerationUnsupported reports that this backend cannot list NFTs by
	// owner at all (the lite-server API has no owner index). It is distinct from
	// ErrUnavailable, which means a real query failed, so callers can answer an
	// empty inventory instead of a provider outage.
	ErrNFTEnumerationUnsupported = errors.New("ton nft owner enumeration unsupported")
)

// NFT opcodes used by the standard TEP-62 NFT contracts. They are declared here
// so the gift/username layers and the offline simulator share the layout.
const (
	// NFTTransferOp starts a standard NFT transfer body.
	NFTTransferOp = 0x5fcc3d14
	// NFTOwnershipAssignedOp is emitted on the new owner's contract.
	NFTOwnershipAssignedOp = 0x05138d91
	// NFTMintOp is the internal mint message a collection accepts.
	NFTMintOp = 0x00000001
)

// NFTItem is one NFT as the chain sees it.
type NFTItem struct {
	// Collection is the collection address; empty for a standalone item.
	Collection string
	// Index is the item index within the collection.
	Index int64
	// Address is the item's own address.
	Address string
	// Owner is the current owner address.
	Owner string
	// Initialized reports whether the item has been minted.
	Initialized bool
	// Metadata is the off-chain metadata URI.
	Metadata string
}

// NFTMintRequest mints one item into a collection for an owner.
type NFTMintRequest struct {
	Collection string
	Index      int64
	Owner      string
	Metadata   string
}

// NFTTransferRequest moves an item to a new owner.
type NFTTransferRequest struct {
	Collection string
	Index      int64
	From       string
	To         string
}

// NFTTransferPayload is the decoded TEP-62 transfer body an owner sends to an
// item contract to move it.
type NFTTransferPayload struct {
	QueryID       uint64
	NewOwner      *address.Address
	ResponseDest  *address.Address
	ForwardAmount int64
}

// BuildNFTTransferBody assembles the TEP-62 `transfer#5fcc3d14` body:
// query_id, new_owner, response_destination, custom_payload(none),
// forward_amount, forward_payload(inline empty).
func BuildNFTTransferBody(queryID uint64, newOwner, responseDest *address.Address, forwardAmount int64) (*cell.Cell, error) {
	if newOwner == nil || forwardAmount < 0 {
		return nil, ErrNFTInputInvalid
	}
	b := cell.BeginCell().
		MustStoreUInt(NFTTransferOp, 32).
		MustStoreUInt(queryID, 64).
		MustStoreAddr(newOwner)
	if responseDest != nil {
		b.MustStoreAddr(responseDest)
	} else {
		b.MustStoreUInt(0, 2) // addr_none$00
	}
	b.MustStoreUInt(0, 1) // custom_payload: Maybe = none
	b.MustStoreCoins(uint64(forwardAmount))
	b.MustStoreUInt(0, 1) // forward_payload: Either = inline (empty)
	return b.EndCell(), nil
}

// ParseNFTTransferBody decodes a TEP-62 transfer body.
func ParseNFTTransferBody(body *cell.Cell) (NFTTransferPayload, error) {
	if body == nil {
		return NFTTransferPayload{}, ErrNFTInputInvalid
	}
	parser, err := body.BeginParse()
	if err != nil {
		return NFTTransferPayload{}, err
	}
	op, err := parser.LoadUInt(32)
	if err != nil || op != uint64(NFTTransferOp) {
		return NFTTransferPayload{}, fmt.Errorf("%w: not an nft transfer", ErrNFTInputInvalid)
	}
	queryID, err := parser.LoadUInt(64)
	if err != nil {
		return NFTTransferPayload{}, err
	}
	newOwner, err := parser.LoadAddr()
	if err != nil {
		return NFTTransferPayload{}, err
	}
	responseDest, err := parser.LoadAddr()
	if err != nil {
		return NFTTransferPayload{}, err
	}
	if hasCustom, err := parser.LoadUInt(1); err != nil {
		return NFTTransferPayload{}, err
	} else if hasCustom == 1 {
		if _, err := parser.LoadRefCell(); err != nil {
			return NFTTransferPayload{}, err
		}
	}
	forwardAmount, err := parser.LoadCoins()
	if err != nil {
		return NFTTransferPayload{}, err
	}
	return NFTTransferPayload{QueryID: queryID, NewOwner: newOwner, ResponseDest: responseDest, ForwardAmount: int64(forwardAmount)}, nil
}

// NFTChain is implemented by chains that host NFT collections. The offline
// simulator and the real network both expose it, so gift and username assets
// can be minted, transferred and resolved without a chain-specific dependency.
type NFTChain interface {
	// NFT returns one item, found=false when it does not exist.
	NFT(ctx context.Context, collection string, index int64) (NFTItem, bool, error)
	// NFTsByOwner pages an owner's items (cursor is opaque).
	NFTsByOwner(ctx context.Context, owner string, limit int, cursor string) ([]NFTItem, string, error)
	// MintNFT creates an item for an owner.
	MintNFT(ctx context.Context, req NFTMintRequest) (NFTItem, error)
	// TransferNFT moves an item; the caller has already authorized and signed.
	TransferNFT(ctx context.Context, req NFTTransferRequest) error
}
