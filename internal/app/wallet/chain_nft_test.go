package wallet

import (
	"context"
	"crypto/ed25519"
	"testing"

	"github.com/xssnick/tonutils-go/address"

	"telesrv/internal/ton"
	"telesrv/internal/ton/offline"
)

func newAddr(seed byte) string {
	hash := make([]byte, 32)
	for i := range hash {
		hash[i] = seed + byte(i)
	}
	return address.NewAddress(0, 0, hash).String()
}

func TestChainTransferNFTMovesOfflineOwnership(t *testing.T) {
	chain := offline.New(ton.NetworkMainnet)
	cipher := testCipher(t)
	pub, priv, _ := ed25519.GenerateKey(nil)
	sender, _ := InitialAddress(pub, false)
	if err := chain.Credit(sender.String(), 5_000_000_000); err != nil {
		t.Fatalf("credit: %v", err)
	}
	item, err := chain.MintNFT(context.Background(), ton.NFTMintRequest{Collection: "gifts", Index: 42, Owner: sender.String()})
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	newOwner := newAddr(90)

	svc, err := NewChainService(chain, cipher, fakeKeyStore{key: sealedKey(t, cipher, priv)}, ton.DefaultGasPolicy(), ton.NetworkMainnet)
	if err != nil {
		t.Fatalf("NewChainService: %v", err)
	}
	if _, err := svc.TransferNFT(context.Background(), NFTTransferRequest{
		FromUserID: 1, ItemAddress: item.Address, ToAddress: newOwner,
	}); err != nil {
		t.Fatalf("TransferNFT: %v", err)
	}
	moved, found, _ := chain.NFT(context.Background(), "gifts", 42)
	if !found || moved.Owner != newOwner {
		t.Fatalf("owner = %s (found=%v), want %s", moved.Owner, found, newOwner)
	}
}
