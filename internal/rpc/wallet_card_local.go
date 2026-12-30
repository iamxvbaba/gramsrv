package rpc

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"telesrv/internal/domain"
	"telesrv/internal/ton"
)

const localWalletGiftPrefix = "gramsrv:"

func localWalletGiftAddress(slug string) string {
	return fmt.Sprintf("0:%x", sha256.Sum256([]byte(localWalletGiftPrefix+slug)))
}
func normalizeLocalWalletGiftAddress(value string) string {
	if len(value) > 256 {
		return ""
	}
	if strings.HasPrefix(value, localWalletGiftPrefix) {
		slug := strings.TrimPrefix(value, localWalletGiftPrefix)
		if slug != "" {
			return localWalletGiftAddress(slug)
		}
		return ""
	}
	address, err := ton.ParseAddress(value)
	if err != nil {
		return ""
	}
	return address.StringRaw()
}

type localWalletCardLayout struct {
	Stickers   []tg.InputWalletCardSticker
	Background string
}

func (r *Router) localWalletCard(ctx context.Context, uid int64, address string, balance int64) (tg.WalletCard, error) {
	card := tg.WalletCard{Address: address, Balance: balance}
	r.applyWalletCardStaking(ctx, uid, &card)
	if r.deps.LocalWalletCards == nil {
		return card, nil
	}
	raw, err := r.deps.LocalWalletCards.CardLayout(uid, address)
	var layout localWalletCardLayout
	if err != nil {
		return card, err
	}
	if len(raw) == 0 {
		return card, nil
	}
	if err := json.Unmarshal(raw, &layout); err != nil {
		return card, err
	}
	if len(layout.Stickers) > 10 {
		return card, fmt.Errorf("invalid wallet card layout")
	}
	err = r.renderLocalWalletCard(ctx, uid, &card, layout)
	return card, err
}
func validWalletCardCoordinates(c tg.MediaAreaCoordinates) bool {
	inRange := func(v, min, max float64) bool { return v >= min && v <= max }
	radius, hasRadius := c.GetRadius()
	return inRange(c.X, 0, 100) && inRange(c.Y, 0, 100) && c.W > 0 && c.W <= 100 && c.H > 0 && c.H <= 100 &&
		inRange(c.Rotation, 0, 360) && (!hasRadius || (radius >= 0 && !math.IsInf(radius, 0)))
}
func (r *Router) setLocalWalletCard(ctx context.Context, uid int64, address string, balance int64, req *tg.WalletSetCardStickersRequest) (*tg.WalletCard, error) {
	if len(req.Stickers) > 10 {
		return nil, tgerr.New(400, "WALLET_STICKER_LIMIT_EXCEEDED")
	}
	seen := make(map[string]bool, len(req.Stickers))
	stickers := append([]tg.InputWalletCardSticker(nil), req.Stickers...)
	for i := range stickers {
		item := &stickers[i]
		item.NftAddress = normalizeLocalWalletGiftAddress(item.NftAddress)
		rotation := math.Mod(item.Coordinates.Rotation, 360)
		if rotation < 0 {
			rotation += 360
		}
		item.Coordinates.Rotation = rotation
		if item.NftAddress == "" || !validWalletCardCoordinates(item.Coordinates) {
			return nil, tgerr.New(400, "WALLET_STICKER_INVALID")
		}
		if seen[item.NftAddress] {
			return nil, tgerr.New(400, "WALLET_STICKER_DUPLICATE")
		}
		seen[item.NftAddress] = true
	}
	background, _ := req.GetBgNftAddress()
	if background != "" {
		background = normalizeLocalWalletGiftAddress(background)
		if background == "" {
			return nil, tgerr.New(400, "WALLET_CARD_BG_NOT_ALLOWED")
		}
	}
	card := &tg.WalletCard{Address: address, Balance: balance}
	r.applyWalletCardStaking(ctx, uid, card)
	layout := localWalletCardLayout{Stickers: stickers, Background: background}
	if err := r.renderLocalWalletCard(ctx, uid, card, layout); err != nil {
		return nil, internalErr()
	}
	if len(card.Stickers) != len(req.Stickers) {
		return nil, tgerr.New(400, "WALLET_NFT_NOT_OWNED")
	}
	if _, ok := card.GetBgNftItem(); background != "" && !ok {
		return nil, tgerr.New(400, "WALLET_NFT_NOT_OWNED")
	}
	data, err := json.Marshal(layout)
	if err != nil {
		return nil, internalErr()
	}
	if err := r.deps.LocalWalletCards.SetCardLayout(uid, address, data); err != nil {
		return nil, internalErr()
	}
	return card, nil
}
func (r *Router) renderLocalWalletCard(ctx context.Context, uid int64, card *tg.WalletCard, layout localWalletCardLayout) error {
	background := normalizeLocalWalletGiftAddress(layout.Background)
	addresses := make([]string, 0, len(layout.Stickers)+1)
	if background != "" {
		addresses = append(addresses, background)
	}
	for _, item := range layout.Stickers {
		if address := normalizeLocalWalletGiftAddress(item.NftAddress); address != "" && address != background {
			addresses = append(addresses, address)
		}
	}
	if len(addresses) == 0 {
		return nil
	}
	items, _, err := r.localWalletCardItems(ctx, uid, card.Address, addresses, 0, len(addresses))
	if err != nil {
		return err
	}
	owned := make(map[string]tg.WalletNftItem, len(items))
	for _, item := range items {
		owned[item.Address] = item
	}
	stickers := make([]tg.WalletCardSticker, 0, len(items))
	for _, input := range layout.Stickers {
		address := normalizeLocalWalletGiftAddress(input.NftAddress)
		item, ok := owned[address]
		if !ok {
			continue
		}
		stickers = append(stickers, tg.WalletCardSticker{Coordinates: input.Coordinates, Nft: item})
	}
	if item, ok := owned[background]; ok {
		card.SetBgNftItem(item)
	}
	if len(stickers) > 0 {
		card.SetStickers(stickers)
	}
	return nil
}

// applyWalletCardStaking fills the Layer 239 wallet.card staking projection
// when the configured wallet has a staking backend and the account has a live
// stake. A missing/disabled backend leaves both optional fields absent.
func (r *Router) applyWalletCardStaking(ctx context.Context, uid int64, card *tg.WalletCard) {
	if card == nil || r == nil || r.deps.Wallet == nil {
		return
	}
	staking, ok := r.deps.Wallet.(WalletStakingService)
	if !ok || !staking.StakingEnabled() {
		return
	}
	info, err := staking.GetStakingInfo(ctx, uid)
	if err != nil {
		return
	}
	if info.Staked > 0 {
		card.SetStakedBalance(info.Staked)
	}
	if info.MonthlyProfit > 0 {
		card.SetMonthlyProfit(info.MonthlyProfit)
	}
}

func (r *Router) localWalletCardItems(ctx context.Context, uid int64, address string, selectors []string, after int64, limit int) ([]tg.WalletNftItem, string, error) {
	items := []tg.WalletNftItem{}
	if r.deps.LocalWalletCardGifts == nil {
		return items, "", nil
	}
	gifts, err := r.deps.LocalWalletCardGifts.LocalWalletCardGifts(ctx, uid, address, selectors, after, limit+1)
	if err != nil {
		return nil, "", err
	}
	var next string
	if len(gifts) > limit {
		gifts = gifts[:limit]
		next = strconv.FormatInt(gifts[limit-1].ID, 10)
	}
	for _, gift := range gifts {
		item := tg.WalletNftItem{Address: localWalletGiftAddress(gift.Slug), OwnerAddress: address, Index: strconv.Itoa(gift.Num)}
		item.SetName(gift.Title)
		item.SetGift(tgUniqueStarGift(gift))
		items = append(items, item)
	}
	return items, next, nil
}
func (r *Router) listLocalWalletCardGifts(ctx context.Context, uid int64, req *tg.WalletGetNftsRequest) (*tg.WalletNftItems, error) {
	link, _, linked, err := r.deps.Wallet.State(ctx, uid)
	if err != nil {
		return nil, walletRPCError(err)
	}
	out := &tg.WalletNftItems{Items: []tg.WalletNftItem{}}
	if !linked || link.Address == "" {
		return out, nil
	}
	var after int64
	if req.Offset != "" {
		after, err = strconv.ParseInt(req.Offset, 10, 64)
		if err != nil || after <= 0 {
			return nil, inputRequestInvalidErr()
		}
	}
	limit := req.Limit
	if limit == 0 {
		limit = 50
	}
	items, next, err := r.localWalletCardItems(ctx, uid, link.Address, nil, after, limit)
	if err != nil {
		return nil, internalErr()
	}
	out.Items = items
	if next != "" {
		out.SetNextOffset(next)
	}
	return out, nil
}
func (r *Router) ownsLocalWalletStatusGift(ctx context.Context, userID int64, gift domain.UniqueStarGift) (bool, error) {
	if r.deps.LocalWalletCards == nil || r.deps.LocalWalletCardGifts == nil || r.deps.Wallet == nil ||
		gift.ID <= 0 || gift.Burned || gift.GiftAddress != "" || gift.OwnerAddress == "" {
		return false, nil
	}
	links, err := r.deps.Wallet.Links(ctx, []int64{userID})
	if err != nil || len(links) != 1 || links[0].UserID != userID {
		return false, err
	}
	linkedAddress, linkErr := domain.CanonicalTONAddress(links[0].Address)
	ownerAddress, ownerErr := domain.CanonicalTONAddress(gift.OwnerAddress)
	if linkErr != nil || ownerErr != nil || linkedAddress != ownerAddress {
		return false, nil
	}
	gifts, err := r.deps.LocalWalletCardGifts.LocalWalletCardGifts(ctx, userID, linkedAddress, []string{gift.Slug}, 0, 1)
	return len(gifts) == 1 && gifts[0].ID == gift.ID, err
}
