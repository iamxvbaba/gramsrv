package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap/zaptest"

	"telesrv/internal/ton"
)

type walletNftFixture struct {
	*walletRPCFixture
	items []ton.NFTItem
	next  string
	err   error
}

func (f *walletNftFixture) NFTs(context.Context, int64, int, string) ([]ton.NFTItem, string, error) {
	return f.items, f.next, f.err
}

func TestWalletGetNftsReturnsChainInventory(t *testing.T) {
	fixture := &walletNftFixture{
		walletRPCFixture: &walletRPCFixture{},
		items:            []ton.NFTItem{{Collection: "EQ-coll", Index: 3, Address: "EQ-item", Owner: "EQ-owner", Initialized: true, Metadata: "https://meta/3.json"}},
		next:             "cursor",
	}
	r := New(Config{}, Deps{Wallet: fixture}, zaptest.NewLogger(t), clock.System)
	out := dispatchWallet230(t, r, &tg.WalletGetNftsRequest{Offset: "", Limit: 10})
	items, ok := out.(*tg.WalletNftItems)
	if !ok || len(items.Items) != 1 {
		t.Fatalf("getNfts = %#v", out)
	}
	item := items.Items[0]
	if item.Address != "EQ-item" || item.OwnerAddress != "EQ-owner" || item.Index != "3" {
		t.Fatalf("item = %+v", item)
	}
	if got, ok := item.GetCollectionAddress(); !ok || got != "EQ-coll" {
		t.Fatalf("collection = %q ok=%v", got, ok)
	}
	if next, ok := items.GetNextOffset(); !ok || next != "cursor" {
		t.Fatalf("next = %q ok=%v", next, ok)
	}
}

func TestWalletGetNftsEmptyWithoutChain(t *testing.T) {
	r := New(Config{}, Deps{Wallet: &walletRPCFixture{}}, zaptest.NewLogger(t), clock.System)
	out := dispatchWallet230(t, r, &tg.WalletGetNftsRequest{Limit: 10})
	items, ok := out.(*tg.WalletNftItems)
	if !ok || len(items.Items) != 0 {
		t.Fatalf("getNfts = %#v", out)
	}
}
