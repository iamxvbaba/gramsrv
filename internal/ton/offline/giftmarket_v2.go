package offline

import "telesrv/internal/ton"

// applyGiftV2FromLocked applies a marketplace ABI v2 body (docs/ton-abi-v2.md)
// from the acting address. The simulator tracks the same sale/offer projections
// the v1 bodies maintain, so the RPC read path is version-independent.
func (c *Chain) applyGiftV2FromLocked(senderKey string, msg ton.GiftV2Message) {
	if msg.Item == nil {
		return
	}
	item := msg.Item.String()
	switch msg.Op {
	case ton.GiftV2SaleCreateOp:
		seller := senderKey
		if msg.Seller != nil {
			seller = msg.Seller.String()
		}
		if owner := c.giftItemOwnerLocked(item); owner != "" && owner != seller {
			return
		}
		c.giftSales[item] = &ton.GiftSale{
			ItemAddress: item, SaleAddress: c.giftMarketAddr, Owner: seller,
			Price: msg.Price, Fixed: msg.Mode&ton.SaleCreateModeFixed != 0,
			FeeBps: int(msg.RoyaltyBps), OfferMinAmount: msg.OfferMin, Listed: true,
		}
		c.setNFTGiftOwnerLocked(item, c.giftMarketAddr)
	case ton.GiftV2SaleChangePriceOp:
		if sale, ok := c.giftSales[item]; ok && sale.Owner == senderKey && sale.Listed {
			sale.Price = msg.Price
		}
	case ton.GiftV2SaleCancelOp:
		if sale, ok := c.giftSales[item]; ok && sale.Owner == senderKey {
			sale.Listed = false
			c.setNFTGiftOwnerLocked(item, senderKey)
		}
	case ton.GiftV2SaleBuyOp:
		if sale, ok := c.giftSales[item]; ok && sale.Listed && sale.Owner != senderKey {
			sale.Listed = false
			recipient := senderKey
			if msg.Recipient != nil {
				recipient = msg.Recipient.String()
			}
			c.setNFTGiftOwnerLocked(item, recipient)
		}
	case ton.GiftV2OfferCreateOp:
		if msg.OfferID == 0 {
			return
		}
		if owner := c.giftItemOwnerLocked(item); owner == senderKey {
			return
		}
		id := int64(msg.OfferID)
		if _, exists := c.giftOffers[id]; exists {
			return
		}
		recipient := ""
		if msg.Recipient != nil {
			recipient = msg.Recipient.String()
		}
		c.giftOffers[id] = &ton.GiftOffer{
			OfferID: id, ItemAddress: item, OfferAddress: c.giftMarketAddr,
			Buyer: senderKey, Recipient: recipient, Amount: msg.Amount,
			ExpiresAt: int64(msg.ExpiresAt), State: ton.GiftOfferPending,
		}
		c.giftItemOffers[item] = append(c.giftItemOffers[item], id)
	case ton.GiftV2OfferAcceptOp:
		id := int64(msg.OfferID)
		seller := senderKey
		if msg.Seller != nil {
			seller = msg.Seller.String()
		}
		if offer, ok := c.giftOffers[id]; ok && offer.State == ton.GiftOfferPending && c.giftOfferSellerLocked(item) == seller {
			offer.State = ton.GiftOfferAccepted
			if sale, ok := c.giftSales[item]; ok {
				sale.Listed = false
			}
			recipient := offer.Recipient
			if recipient == "" {
				recipient = offer.Buyer
			}
			c.setNFTGiftOwnerLocked(item, recipient)
		}
	case ton.GiftV2OfferDeclineOp:
		id := int64(msg.OfferID)
		if offer, ok := c.giftOffers[id]; ok && offer.State == ton.GiftOfferPending && c.giftOfferSellerLocked(item) == senderKey {
			offer.State = ton.GiftOfferDeclined
		}
	case ton.GiftV2OfferCancelOp:
		id := int64(msg.OfferID)
		if offer, ok := c.giftOffers[id]; ok && offer.State == ton.GiftOfferPending && offer.Buyer == senderKey {
			offer.State = ton.GiftOfferCancelled
		}
	case ton.GiftV2OfferExpireOp:
		// External and permissionless: anyone may refund an expired offer.
		id := int64(msg.OfferID)
		if offer, ok := c.giftOffers[id]; ok && offer.State == ton.GiftOfferPending &&
			offer.ExpiresAt > 0 && c.now().Unix() >= offer.ExpiresAt {
			offer.State = ton.GiftOfferExpired
		}
	}
}
