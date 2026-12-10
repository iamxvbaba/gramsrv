package rpc

import (
	"context"
	"slices"
	"testing"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"telesrv/internal/domain"
	"telesrv/internal/ton"
)

type localCardFixture struct {
	data  []byte
	gifts []domain.UniqueStarGift
}

func (s *localCardFixture) CardLayout(int64, string) ([]byte, error) { return s.data, nil }
func (s *localCardFixture) SetCardLayout(_ int64, _ string, data []byte) error {
	s.data = data
	return nil
}
func (s *localCardFixture) LocalWalletCardGifts(_ context.Context, _ int64, _ string, selectors []string, after int64, limit int) ([]domain.UniqueStarGift, error) {
	gifts := make([]domain.UniqueStarGift, 0, limit)
	for _, gift := range s.gifts {
		if gift.ID > after && len(gifts) < limit && (selectors == nil || slices.Contains(selectors, localWalletGiftAddress(gift.Slug)) || slices.Contains(selectors, gift.Slug)) {
			gifts = append(gifts, gift)
		}
	}
	return gifts, nil
}
func TestLocalCardCanonicalAddressesAndOwnership(t *testing.T) {
	ctx := context.Background()
	store := &localCardFixture{gifts: []domain.UniqueStarGift{{ID: 3, Slug: "Heart-3"}, {ID: 8, Slug: "Heart-8"}}}
	r := &Router{deps: Deps{LocalWalletCards: store, LocalWalletCardGifts: store}}
	legacy := "gramsrv:Heart-3"
	canonical := localWalletGiftAddress("Heart-3")
	parsed, err := ton.ParseAddress(canonical)
	if err != nil || parsed.StringRaw() != canonical {
		t.Fatalf("non-canonical gift address: %q, %v", canonical, err)
	}
	input := tg.InputWalletCardSticker{NftAddress: legacy, Coordinates: tg.MediaAreaCoordinates{X: 50, Y: 50, W: 20, H: 20, Rotation: -30}}
	req := &tg.WalletSetCardStickersRequest{Stickers: []tg.InputWalletCardSticker{input}}
	req.SetBgNftAddress(parsed.String())
	card, err := r.setLocalWalletCard(ctx, 1, "wallet", 0, req)
	if err != nil || len(card.Stickers) != 1 || card.Stickers[0].Coordinates.Rotation != 330 || card.BgNftItem.Address != canonical {
		t.Fatalf("card save = %+v, %v", card, err)
	}
	for _, expected := range []float64{0, 12.5} {
		req.Stickers[0].Coordinates.SetRadius(expected)
		if _, err := r.setLocalWalletCard(ctx, 1, "wallet", 0, req); err != nil {
			t.Fatal(err)
		}
		reloaded, err := r.localWalletCard(ctx, 1, "wallet", 0)
		if err != nil || len(reloaded.Stickers) != 1 {
			t.Fatalf("reload wallet card: %+v, %v", reloaded, err)
		}
		radius, present := reloaded.Stickers[0].Coordinates.GetRadius()
		if !present || radius != expected {
			t.Fatalf("reloaded radius = %v, present %v; want %v", radius, present, expected)
		}
	}
	items, next, err := r.localWalletCardItems(ctx, 1, "wallet", nil, 0, 1)
	if err != nil || len(items) != 1 || next != "3" {
		t.Fatalf("first page = %d, %q, %v", len(items), next, err)
	}
	items, next, err = r.localWalletCardItems(ctx, 1, "wallet", nil, 3, 1)
	if err != nil || len(items) != 1 || next != "" || items[0].Address != localWalletGiftAddress("Heart-8") {
		t.Fatalf("second page = %d, %q, %v", len(items), next, err)
	}
	input.NftAddress = canonical
	req.Stickers = append(req.Stickers, input)
	if _, err := r.setLocalWalletCard(ctx, 1, "wallet", 0, req); !tgerr.Is(err, "WALLET_STICKER_DUPLICATE") {
		t.Fatalf("duplicate = %v", err)
	}
	req.Stickers = []tg.InputWalletCardSticker{input}
	store.gifts = nil
	if _, err := r.setLocalWalletCard(ctx, 1, "wallet", 0, req); !tgerr.Is(err, "WALLET_NFT_NOT_OWNED") {
		t.Fatalf("unowned = %v", err)
	}
	if got, err := r.localWalletCard(ctx, 1, "wallet", 0); err != nil || len(got.Stickers) != 0 {
		t.Fatal("released gift still displayed")
	}
	req.Stickers = make([]tg.InputWalletCardSticker, 11)
	if _, err := r.setLocalWalletCard(ctx, 1, "wallet", 0, req); !tgerr.Is(err, "WALLET_STICKER_LIMIT_EXCEEDED") {
		t.Fatalf("limit = %v", err)
	}
}
func TestLocalWalletGiftStatusRequiresLinkedOwner(t *testing.T) {
	ctx := context.Background()
	addr, err := ton.ParseAddress(localWalletGiftAddress("owner"))
	if err != nil {
		t.Fatal(err)
	}
	gift := domain.UniqueStarGift{ID: 3, Slug: "Heart-3", OwnerAddress: addr.StringRaw()}
	store := &localCardFixture{gifts: []domain.UniqueStarGift{gift}}
	wallet := &walletRPCFixture{links: []domain.WalletLink{{UserID: 1, Address: addr.String()}}}
	r := &Router{deps: Deps{LocalWalletCards: store, LocalWalletCardGifts: store, Wallet: wallet}}
	if ok, err := r.ownsLocalWalletStatusGift(ctx, 1, gift); err != nil || !ok {
		t.Fatalf("linked owner rejected: %v, %v", ok, err)
	}
	if ok, err := r.ownsLocalWalletStatusGift(ctx, 2, gift); err != nil || ok {
		t.Fatalf("foreign owner accepted: %v, %v", ok, err)
	}
	store.gifts = nil
	if ok, err := r.ownsLocalWalletStatusGift(ctx, 1, gift); err != nil || ok {
		t.Fatalf("gift missing from wallet ledger accepted: %v, %v", ok, err)
	}
}
func TestLocalCardBackdropWithoutSticker(t *testing.T) {
	ctx := context.Background()
	store := &localCardFixture{gifts: []domain.UniqueStarGift{{ID: 8, Slug: "Heart-8"}}}
	r := &Router{deps: Deps{LocalWalletCards: store, LocalWalletCardGifts: store}}
	background := localWalletGiftAddress("Heart-8")
	req := &tg.WalletSetCardStickersRequest{}
	req.SetBgNftAddress(background)
	card, err := r.setLocalWalletCard(ctx, 1, "wallet", 0, req)
	if err != nil || len(card.Stickers) != 0 || card.BgNftItem.Address != background {
		t.Fatalf("card save = %+v, %v", card, err)
	}
	reloaded, err := r.localWalletCard(ctx, 1, "wallet", 0)
	if err != nil || len(reloaded.Stickers) != 0 || reloaded.BgNftItem.Address != background {
		t.Fatalf("card reload = %+v, %v", reloaded, err)
	}
	req.SetBgNftAddress(localWalletGiftAddress("Heart-9"))
	if _, err := r.setLocalWalletCard(ctx, 1, "wallet", 0, req); !tgerr.Is(err, "WALLET_NFT_NOT_OWNED") {
		t.Fatalf("unowned background = %v", err)
	}
	store.gifts = nil
	reloaded, err = r.localWalletCard(ctx, 1, "wallet", 0)
	if _, ok := reloaded.GetBgNftItem(); err != nil || ok {
		t.Fatalf("released background = %+v, %v", reloaded, err)
	}
}
