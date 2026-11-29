package ton

import (
	"context"
	"fmt"
	"math/big"

	"github.com/xssnick/tonutils-go/ton/nft"
)

// NFT reads a real NFT item's owner and metadata. Writes need the collection's
// contract and a signing key, which are deployment-specific, so MintNFT and
// TransferNFT are unavailable on the generic network client; a deployment that
// owns a collection should layer its own signer on top (see the gift and
// username layers).
func (c *Client) NFT(ctx context.Context, collection string, index int64) (NFTItem, bool, error) {
	if index < 0 {
		return NFTItem{}, false, ErrNFTInputInvalid
	}
	collectionAddr, err := ParseAddress(collection)
	if err != nil {
		return NFTItem{}, false, err
	}
	api, err := c.connect(ctx)
	if err != nil {
		return NFTItem{}, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, c.cfg.RequestTimeout)
	defer cancel()
	itemAddr, err := nft.NewCollectionClient(api, collectionAddr).GetNFTAddressByIndex(ctx, big.NewInt(index))
	if err != nil {
		// An unminted index has no address; treat any lookup failure as absence
		// rather than an outage so callers can render "not minted".
		return NFTItem{}, false, nil
	}
	data, err := nft.NewItemClient(api, itemAddr).GetNFTData(ctx)
	if err != nil {
		return NFTItem{}, false, fmt.Errorf("%w: nft data: %v", ErrUnavailable, err)
	}
	item := NFTItem{
		Collection:  collectionAddr.String(),
		Index:       index,
		Address:     itemAddr.String(),
		Initialized: data.Initialized,
	}
	if data.OwnerAddress != nil {
		item.Owner = data.OwnerAddress.String()
	}
	if offchain, ok := data.Content.(*nft.ContentOffchain); ok {
		item.Metadata = offchain.URI
	}
	return item, true, nil
}

// NFTsByOwner needs an indexer; the lite server API has no owner enumeration.
// It reports ErrNFTEnumerationUnsupported (not ErrUnavailable) so the wallet
// answers an empty inventory rather than a provider outage.
func (c *Client) NFTsByOwner(context.Context, string, int, string) ([]NFTItem, string, error) {
	return nil, "", fmt.Errorf("%w: nft owner enumeration requires an indexer", ErrNFTEnumerationUnsupported)
}

// MintNFT is unavailable on the generic client.
func (c *Client) MintNFT(context.Context, NFTMintRequest) (NFTItem, error) {
	return NFTItem{}, fmt.Errorf("%w: nft mint requires a collection signer", ErrUnavailable)
}

// TransferNFT is unavailable on the generic client.
func (c *Client) TransferNFT(context.Context, NFTTransferRequest) error {
	return fmt.Errorf("%w: nft transfer requires the item contract signer", ErrUnavailable)
}

var _ NFTChain = (*Client)(nil)
