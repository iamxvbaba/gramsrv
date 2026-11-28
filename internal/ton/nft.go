package ton

import (
	"context"
	"errors"
)

// NFT errors shared by the offline and on-chain implementations.
var (
	ErrNFTNotFound     = errors.New("ton nft not found")
	ErrNFTNotOwned     = errors.New("ton nft not owned by sender")
	ErrNFTInputInvalid = errors.New("ton nft input invalid")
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
