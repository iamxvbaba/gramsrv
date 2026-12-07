package offline

import (
	"context"
	"fmt"

	"github.com/xssnick/tonutils-go/tvm/cell"

	"telesrv/internal/ton"
)

// SetGiftMarketAddress configures the marketplace contract the simulator applies
// marketplace bodies for. An empty or invalid address disables the marketplace.
func (c *Chain) SetGiftMarketAddress(raw string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.setGiftMarketAddressLocked(raw)
}

func (c *Chain) setGiftMarketAddressLocked(raw string) {
	if raw == "" {
		c.giftMarketAddr = ""
		return
	}
	addr, err := ton.ParseAddress(raw)
	if err != nil {
		c.giftMarketAddr = ""
		return
	}
	c.giftMarketAddr = addr.String()
}

// GiftMarketAddress returns the configured marketplace address, if any.
func (c *Chain) GiftMarketAddress() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.giftMarketAddr
}

// SetGiftMarketABI records the message set the configured marketplace speaks.
// ABIV1 (the default) keeps legacy bodies; ABIV2 selects the v2 bodies.
func (c *Chain) SetGiftMarketABI(v ton.ABIVersion) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if v != ton.ABIV2 {
		v = ton.ABIV1
	}
	c.giftMarketABI = v
}

// GiftMarketABI reports the configured marketplace ABI version.
func (c *Chain) GiftMarketABI() ton.ABIVersion {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.giftMarketABI == ton.ABIV2 {
		return ton.ABIV2
	}
	return ton.ABIV1
}

// GiftSale returns one item's listing.
func (c *Chain) GiftSale(_ context.Context, itemAddress string) (ton.GiftSale, bool, error) {
	key, err := normalizeGiftAddress(itemAddress)
	if err != nil {
		return ton.GiftSale{}, false, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	sale, ok := c.giftSales[key]
	if !ok {
		return ton.GiftSale{}, false, nil
	}
	return *sale, true, nil
}

// GiftOffer returns one offer by id, folding expiry into the state.
func (c *Chain) GiftOffer(_ context.Context, offerID int64) (ton.GiftOffer, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	offer, ok := c.giftOffers[offerID]
	if !ok {
		return ton.GiftOffer{}, false, nil
	}
	out := *offer
	if out.State == ton.GiftOfferPending && out.ExpiresAt > 0 && c.now().Unix() >= out.ExpiresAt {
		out.State = ton.GiftOfferExpired
	}
	return out, true, nil
}

// GiftOffers pages an item's offers, newest id first.
func (c *Chain) GiftOffers(_ context.Context, itemAddress string, limit int) ([]ton.GiftOffer, error) {
	key, err := normalizeGiftAddress(itemAddress)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := c.giftItemOffers[key]
	out := make([]ton.GiftOffer, 0, limit)
	for i := len(ids) - 1; i >= 0 && len(out) < limit; i-- {
		offer, ok := c.giftOffers[ids[i]]
		if !ok {
			continue
		}
		value := *offer
		if value.State == ton.GiftOfferPending && value.ExpiresAt > 0 && c.now().Unix() >= value.ExpiresAt {
			value.State = ton.GiftOfferExpired
		}
		out = append(out, value)
	}
	return out, nil
}

// ApplyGiftMarket applies one marketplace body from a sender address. It is the
// public seam the RPC tests use; production applies the same bodies through
// SendExternal.
func (c *Chain) ApplyGiftMarket(senderAddress string, body *cell.Cell) error {
	sender, err := ton.ParseAddress(senderAddress)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.giftMarketAddr == "" {
		return ton.ErrGiftMarketDisabled
	}
	return c.applyGiftMarketFromLocked(sender.String(), body)
}

// applyGiftMarketLocked is called from SendExternal with c.mu held; senderKey is
// the on-chain actor (seller, buyer or offerer).
func (c *Chain) applyGiftMarketLocked(senderKey string, body *cell.Cell) {
	_ = c.applyGiftMarketFromLocked(senderKey, body)
}

func (c *Chain) applyGiftMarketFromLocked(senderKey string, body *cell.Cell) error {
	// The v1 and v2 opcode prefixes are disjoint, so a body is classified by
	// its opcode: try v2 first, then fall through to the legacy set.
	if v2, ok, err := ton.ParseGiftV2Body(body); err != nil {
		return err
	} else if ok {
		c.applyGiftV2FromLocked(senderKey, v2)
		return nil
	}
	msg, ok, err := ton.ParseGiftMarketBody(body)
	if err != nil {
		return err
	}
	if !ok || msg.Item == nil {
		return nil
	}
	item := msg.Item.String()
	switch msg.Op {
	case ton.GiftMarketListOp:
		if owner := c.giftItemOwnerLocked(item); owner != "" && owner != senderKey {
			return nil
		}
		c.giftSales[item] = &ton.GiftSale{
			ItemAddress: item, SaleAddress: c.giftMarketAddr, Owner: senderKey,
			Price: msg.Price, Fixed: msg.Fixed, Listed: true,
		}
		c.setNFTGiftOwnerLocked(item, c.giftMarketAddr)
	case ton.GiftMarketUpdatePriceOp:
		if sale, ok := c.giftSales[item]; ok && sale.Owner == senderKey {
			sale.Price = msg.Price
		}
	case ton.GiftMarketCancelSaleOp:
		if sale, ok := c.giftSales[item]; ok && sale.Owner == senderKey {
			sale.Listed = false
			c.setNFTGiftOwnerLocked(item, senderKey)
		}
	case ton.GiftMarketBuyOp:
		if sale, ok := c.giftSales[item]; ok && sale.Listed && sale.Owner != senderKey {
			sale.Listed = false
			c.setNFTGiftOwnerLocked(item, senderKey)
		}
	case ton.GiftMarketOfferOp:
		if msg.OfferID <= 0 {
			return nil
		}
		// An owner cannot bid on its own item.
		if owner := c.giftItemOwnerLocked(item); owner == senderKey {
			return nil
		}
		if _, exists := c.giftOffers[msg.OfferID]; exists {
			return nil
		}
		offer := &ton.GiftOffer{
			OfferID: msg.OfferID, ItemAddress: item, OfferAddress: c.giftMarketAddr,
			Buyer: senderKey, Amount: msg.Amount, ExpiresAt: c.now().Unix() + int64(msg.Duration),
			State: ton.GiftOfferPending,
		}
		c.giftOffers[msg.OfferID] = offer
		c.giftItemOffers[item] = append(c.giftItemOffers[item], msg.OfferID)
	case ton.GiftMarketAcceptOfferOp:
		// Only the seller accepts, and the sold item leaves the marketplace.
		if offer, ok := c.giftOffers[msg.OfferID]; ok && offer.State == ton.GiftOfferPending && c.giftOfferSellerLocked(item) == senderKey {
			offer.State = ton.GiftOfferAccepted
			if sale, ok := c.giftSales[item]; ok {
				sale.Listed = false
			}
			c.setNFTGiftOwnerLocked(item, offer.Buyer)
		}
	case ton.GiftMarketDeclineOfferOp:
		if offer, ok := c.giftOffers[msg.OfferID]; ok && offer.State == ton.GiftOfferPending && c.giftOfferSellerLocked(item) == senderKey {
			offer.State = ton.GiftOfferDeclined
		}
	case ton.GiftMarketCancelOfferOp:
		// Only the buyer withdraws its own offer.
		if offer, ok := c.giftOffers[msg.OfferID]; ok && offer.State == ton.GiftOfferPending && offer.Buyer == senderKey {
			offer.State = ton.GiftOfferCancelled
		}
	}
	return nil
}

// giftItemOwnerLocked is the item's current owner as the simulator tracks it, or
// "" when the item is unknown.
func (c *Chain) giftItemOwnerLocked(item string) string {
	key, ok := c.nftByAddress[item]
	if !ok {
		return ""
	}
	return c.nfts[key].Owner
}

// giftOfferSellerLocked is the seller who may accept/decline an offer: the live
// listing's owner, falling back to the item owner when there is no listing.
func (c *Chain) giftOfferSellerLocked(item string) string {
	if sale, ok := c.giftSales[item]; ok {
		return sale.Owner
	}
	return c.giftItemOwnerLocked(item)
}

func (c *Chain) setNFTGiftOwnerLocked(item, owner string) {
	key, ok := c.nftByAddress[item]
	if !ok {
		return
	}
	nft := c.nfts[key]
	nft.Owner = owner
	c.nfts[key] = nft
}

func normalizeGiftAddress(raw string) (string, error) {
	addr, err := ton.ParseAddress(raw)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ton.ErrGiftMarketInputInvalid, err)
	}
	return addr.String(), nil
}

var _ ton.GiftMarketChain = (*Chain)(nil)

var _ ton.GiftMarketConfigurer = (*Chain)(nil)
