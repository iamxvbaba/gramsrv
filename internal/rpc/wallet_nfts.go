package rpc

import (
	"context"
	"errors"
	"strconv"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"

	walletapp "telesrv/internal/app/wallet"
	"telesrv/internal/ton"
)

// WalletNFTService is implemented by app/wallet when an NFT chain is wired. It
// powers wallet.getNfts; without it the method reports an empty inventory.
type WalletNFTService interface {
	NFTs(ctx context.Context, userID int64, limit int, cursor string) ([]ton.NFTItem, string, error)
}

func (r *Router) onWalletGetNfts(ctx context.Context, req *tg.WalletGetNftsRequest) (any, error) {
	uid, _, err := r.walletCaller(ctx, "nfts", 60)
	if err != nil {
		return nil, err
	}
	if req.Limit < 0 || req.Limit > 100 {
		return nil, inputRequestInvalidErr()
	}
	if r.deps.LocalWalletCards != nil {
		return r.listLocalWalletCardGifts(ctx, uid, req)
	}
	nftService, ok := r.deps.Wallet.(WalletNFTService)
	if !ok {
		return &tg.WalletNftItems{Items: []tg.WalletNftItem{}, NextOffset: ""}, nil
	}
	items, next, err := nftService.NFTs(ctx, uid, req.Limit, req.Offset)
	if err != nil {
		switch {
		case errors.Is(err, walletapp.ErrChainDisabled), errors.Is(err, ton.ErrNFTEnumerationUnsupported):
			// No inventory source, or one that cannot enumerate by owner: report an
			// empty collection rather than claiming the provider is down.
			return &tg.WalletNftItems{Items: []tg.WalletNftItem{}, NextOffset: ""}, nil
		case errors.Is(err, ton.ErrUnavailable):
			return nil, tgerr.New(503, "WALLET_PROVIDER_UNAVAILABLE")
		}
		return nil, internalErr()
	}
	out := &tg.WalletNftItems{Items: make([]tg.WalletNftItem, 0, len(items))}
	for _, item := range items {
		out.Items = append(out.Items, tgWalletNftItem(item))
	}
	if next != "" {
		out.SetNextOffset(next)
	}
	return out, nil
}

func tgWalletNftItem(item ton.NFTItem) tg.WalletNftItem {
	out := tg.WalletNftItem{
		Address:      item.Address,
		OwnerAddress: item.Owner,
		Index:        strconv.FormatInt(item.Index, 10),
	}
	if item.Collection != "" {
		out.SetCollectionAddress(item.Collection)
	}
	if item.Metadata != "" {
		out.SetContentURL(&tg.WebDocument{URL: item.Metadata})
	}
	return out
}
