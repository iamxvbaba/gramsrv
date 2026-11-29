package offline

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strconv"

	"github.com/xssnick/tonutils-go/address"

	"telesrv/internal/ton"
)

func nftKey(collection string, index int64) string {
	return collection + ":" + strconv.FormatInt(index, 10)
}

// deriveNFTAddress gives an item a stable address from its collection and index.
func deriveNFTAddress(collection string, index int64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%d", collection, index)))
	return address.NewAddress(0, 0, sum[:]).String()
}

// MintNFT implements ton.NFTChain.
func (c *Chain) MintNFT(_ context.Context, req ton.NFTMintRequest) (ton.NFTItem, error) {
	if req.Index < 0 || req.Owner == "" {
		return ton.NFTItem{}, ton.ErrNFTInputInvalid
	}
	owner, err := ton.ParseAddress(req.Owner)
	if err != nil {
		return ton.NFTItem{}, ton.ErrNFTInputInvalid
	}
	item := ton.NFTItem{
		Collection:  req.Collection,
		Index:       req.Index,
		Address:     deriveNFTAddress(req.Collection, req.Index),
		Owner:       owner.String(),
		Initialized: true,
		Metadata:    req.Metadata,
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nfts[nftKey(req.Collection, req.Index)] = item
	c.nftByAddress[item.Address] = nftKey(req.Collection, req.Index)
	return item, nil
}

// NFT implements ton.NFTChain.
func (c *Chain) NFT(_ context.Context, collection string, index int64) (ton.NFTItem, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	item, ok := c.nfts[nftKey(collection, index)]
	return item, ok, nil
}

// NFTsByOwner implements ton.NFTChain.
func (c *Chain) NFTsByOwner(_ context.Context, owner string, limit int, cursor string) ([]ton.NFTItem, string, error) {
	addr, err := ton.ParseAddress(owner)
	if err != nil {
		return nil, "", ton.ErrNFTInputInvalid
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	offset := 0
	if cursor != "" {
		parsed, err := strconv.Atoi(cursor)
		if err != nil || parsed < 0 {
			return nil, "", ton.ErrNFTInputInvalid
		}
		offset = parsed
	}
	key := addr.String()
	c.mu.Lock()
	defer c.mu.Unlock()
	matched := make([]ton.NFTItem, 0, len(c.nfts))
	for _, item := range c.nfts {
		if item.Owner == key {
			matched = append(matched, item)
		}
	}
	slices.SortFunc(matched, func(a, b ton.NFTItem) int {
		if a.Address < b.Address {
			return -1
		}
		if a.Address > b.Address {
			return 1
		}
		return 0
	})
	if offset >= len(matched) {
		return []ton.NFTItem{}, "", nil
	}
	end := offset + limit
	next := ""
	if end < len(matched) {
		next = strconv.Itoa(end)
	} else {
		end = len(matched)
	}
	return matched[offset:end], next, nil
}

// TransferNFT implements ton.NFTChain.
func (c *Chain) TransferNFT(_ context.Context, req ton.NFTTransferRequest) error {
	if req.To == "" || req.From == "" {
		return ton.ErrNFTInputInvalid
	}
	from, err := ton.ParseAddress(req.From)
	if err != nil {
		return ton.ErrNFTInputInvalid
	}
	to, err := ton.ParseAddress(req.To)
	if err != nil {
		return ton.ErrNFTInputInvalid
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	key := nftKey(req.Collection, req.Index)
	item, ok := c.nfts[key]
	if !ok {
		return ton.ErrNFTNotFound
	}
	if item.Owner != from.String() {
		return ton.ErrNFTNotOwned
	}
	item.Owner = to.String()
	c.nfts[key] = item
	return nil
}
