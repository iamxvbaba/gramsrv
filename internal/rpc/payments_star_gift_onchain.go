package rpc

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"github.com/iamxvbaba/td/tlprofile"

	"telesrv/internal/domain"
	"telesrv/internal/ton"
)

// Layer 234 adds the onchain collectible-gift marketplace plus wallet-direct
// Stars revenue withdrawal.
//
// The sale/offer methods return TON transaction payloads the calling wallet
// signs. telesrv builds those payloads from its own gift-marketplace contract
// (internal/ton/giftmarket.go) when one is configured; the marketplace contract
// address is the item's on-chain address's sale host. Without a configured
// marketplace or an on-chain gift the methods fail closed, so a Layer 234 client
// never receives a fabricated payload.
func (r *Router) registerStarGiftOnchain(d *tlprofile.Dispatcher) {
	registerRPC[*tg.PaymentsBuyStarGiftOnchainRequest](d, tlprofile.SemanticMethodPaymentsBuyStarGiftOnchain, func(ctx context.Context, req *tg.PaymentsBuyStarGiftOnchainRequest) (any, error) {
		return r.onPaymentsBuyStarGiftOnchain(ctx, req)
	})
	registerRPC[*tg.PaymentsUpdateStarGiftOnchainPriceRequest](d, tlprofile.SemanticMethodPaymentsUpdateStarGiftOnchainPrice, func(ctx context.Context, req *tg.PaymentsUpdateStarGiftOnchainPriceRequest) (any, error) {
		return r.onPaymentsUpdateStarGiftOnchainPrice(ctx, req)
	})
	registerRPC[*tg.PaymentsCancelStarGiftOnchainSaleRequest](d, tlprofile.SemanticMethodPaymentsCancelStarGiftOnchainSale, func(ctx context.Context, req *tg.PaymentsCancelStarGiftOnchainSaleRequest) (any, error) {
		return r.onPaymentsCancelStarGiftOnchainSale(ctx, req)
	})
	registerRPC[*tg.PaymentsSendStarGiftOnchainOfferRequest](d, tlprofile.SemanticMethodPaymentsSendStarGiftOnchainOffer, func(ctx context.Context, req *tg.PaymentsSendStarGiftOnchainOfferRequest) (any, error) {
		return r.onPaymentsSendStarGiftOnchainOffer(ctx, req)
	})
	registerRPC[*tg.PaymentsAcceptStarGiftOnchainOfferRequest](d, tlprofile.SemanticMethodPaymentsAcceptStarGiftOnchainOffer, func(ctx context.Context, req *tg.PaymentsAcceptStarGiftOnchainOfferRequest) (any, error) {
		return r.onPaymentsAcceptStarGiftOnchainOffer(ctx, req)
	})
	registerRPC[*tg.PaymentsDeclineStarGiftOnchainOfferRequest](d, tlprofile.SemanticMethodPaymentsDeclineStarGiftOnchainOffer, func(ctx context.Context, req *tg.PaymentsDeclineStarGiftOnchainOfferRequest) (any, error) {
		return r.onPaymentsDeclineStarGiftOnchainOffer(ctx, req)
	})
	registerRPC[*tg.PaymentsCancelStarGiftOnchainOfferRequest](d, tlprofile.SemanticMethodPaymentsCancelStarGiftOnchainOffer, func(ctx context.Context, req *tg.PaymentsCancelStarGiftOnchainOfferRequest) (any, error) {
		return r.onPaymentsCancelStarGiftOnchainOffer(ctx, req)
	})
	registerRPC[*tg.PaymentsWithdrawStarsRevenueToWalletRequest](d, tlprofile.SemanticMethodPaymentsWithdrawStarsRevenueToWallet, func(ctx context.Context, req *tg.PaymentsWithdrawStarsRevenueToWalletRequest) (any, error) {
		return r.onPaymentsWithdrawStarsRevenueToWallet(ctx, req)
	})
}

func starGiftOnchainUnavailableErr() error {
	return tgerr.New(400, "STARGIFT_ONCHAIN_UNAVAILABLE")
}

func starGiftOwnerInvalidErr() error {
	return tgerr.New(400, "STARGIFT_OWNER_INVALID")
}

// onchainGiftOfferStore persists and resolves on-chain gift offers as service
// messages, so offer_msg_id is a real message id (app/stargifts + postgres).
type onchainGiftOfferStore interface {
	SendOnchainOffer(ctx context.Context, req domain.StarGiftOfferRequest) (domain.StarGiftOfferResult, error)
	ResolveOnchainOffer(ctx context.Context, req domain.StarGiftResolveOfferRequest) (domain.StarGiftOfferResult, error)
}

// onchainRequester authenticates the caller and returns their user id.
func (r *Router) onchainRequester(ctx context.Context) (int64, error) {
	userID, ok, err := r.currentUserID(ctx)
	if err != nil {
		return 0, internalErr()
	}
	if !ok || userID == 0 {
		return 0, authKeyUnregisteredErr()
	}
	return userID, nil
}

// onchainGiftMarket returns the configured marketplace and its address.
func (r *Router) onchainGiftMarket() (ton.GiftMarketChain, string) {
	if r.deps.GiftMarket == nil {
		return nil, ""
	}
	return r.deps.GiftMarket, r.deps.GiftMarket.GiftMarketAddress()
}

// onchainGift resolves an exported collectible by slug and returns its on-chain
// item address. It fails closed for an unknown slug or a not-yet-exported gift.
func (r *Router) onchainGift(ctx context.Context, slug string) (domain.UniqueStarGift, string, error) {
	if r.deps.Gifts == nil {
		return domain.UniqueStarGift{}, "", starGiftInvalidErr()
	}
	gift, found, err := r.deps.Gifts.UniqueBySlug(ctx, slug)
	if err != nil {
		return domain.UniqueStarGift{}, "", internalErr()
	}
	if !found {
		return domain.UniqueStarGift{}, "", starGiftInvalidErr()
	}
	if gift.GiftAddress == "" || gift.Burned {
		return domain.UniqueStarGift{}, "", starGiftOnchainUnavailableErr()
	}
	return gift, gift.GiftAddress, nil
}

func (r *Router) giftMarketQueryID() uint64 {
	return uint64(r.clock.Now().UnixNano())
}

// onchainGiftOwnedBy reports whether the caller's verified wallet owns the gift
// at its on-chain address, so a non-owner cannot be handed a payload the
// marketplace contract will only reject (and pay gas for).
func (r *Router) onchainGiftOwnedBy(ctx context.Context, userID int64, gift domain.UniqueStarGift) bool {
	if r.deps.Wallet == nil || strings.TrimSpace(gift.OwnerAddress) == "" {
		return false
	}
	links, err := r.deps.Wallet.Links(ctx, []int64{userID})
	if err != nil || len(links) == 0 || strings.TrimSpace(links[0].Address) == "" {
		return false
	}
	owner, err := ton.ParseAddress(gift.OwnerAddress)
	if err != nil {
		return links[0].Address == gift.OwnerAddress
	}
	bound, err := ton.ParseAddress(links[0].Address)
	if err != nil {
		return false
	}
	return owner.String() == bound.String()
}

// onchainSellerUser resolves the gift's on-chain owner address back to the
// account bound to it, so an on-chain offer reaches the real seller.
func (r *Router) onchainSellerUser(ctx context.Context, ownerAddress string) (int64, bool) {
	if r.deps.Wallet == nil || strings.TrimSpace(ownerAddress) == "" {
		return 0, false
	}
	userID, found, err := r.deps.Wallet.UserByAddress(ctx, ownerAddress)
	if err != nil || !found || userID <= 0 {
		return 0, false
	}
	return userID, true
}

// onchainGiftMarketSale reads the live listing for an item, found=false when the
// marketplace is unconfigured or the item is not listed.
func (r *Router) onchainGiftMarketSale(ctx context.Context, itemAddress string) (ton.GiftSale, bool, error) {
	if r.deps.GiftMarket == nil {
		return ton.GiftSale{}, false, nil
	}
	return r.deps.GiftMarket.GiftSale(ctx, itemAddress)
}

func (r *Router) onPaymentsBuyStarGiftOnchain(ctx context.Context, req *tg.PaymentsBuyStarGiftOnchainRequest) (any, error) {
	userID, err := r.onchainRequester(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil || req.Slug == "" {
		return nil, starGiftInvalidErr()
	}
	if req.ExpectedAmount <= 0 {
		return nil, starsAmountInvalidErr()
	}
	if peer, ok := req.GetPeer(); ok {
		if _, err := r.checkedDomainPeerFromInputPeer(ctx, userID, peer); err != nil {
			return nil, err
		}
	}
	_, market := r.onchainGiftMarket()
	if market == "" {
		return nil, starGiftOnchainUnavailableErr()
	}
	gift, itemAddress, err := r.onchainGift(ctx, req.Slug)
	if err != nil {
		return nil, err
	}
	if r.onchainGiftOwnedBy(ctx, userID, gift) {
		return nil, starGiftInvalidErr()
	}
	sale, found, err := r.onchainGiftMarketSale(ctx, itemAddress)
	if err != nil {
		return nil, starGiftOnchainUnavailableErr()
	}
	if !found || !sale.Listed || !sale.Fixed {
		return nil, starGiftInvalidErr()
	}
	if sale.Price != req.ExpectedAmount {
		return nil, starsAmountInvalidErr()
	}
	item, err := ton.ParseAddress(itemAddress)
	if err != nil {
		return nil, starGiftOnchainUnavailableErr()
	}
	body, err := ton.BuildGiftBuyBody(r.giftMarketQueryID(), item, req.ExpectedAmount)
	if err != nil {
		return nil, starGiftOnchainUnavailableErr()
	}
	return &tg.PaymentsStarGiftOnchainFixedSalePayload{
		SaleAddress: market,
		Messages: []tg.PaymentsStarGiftOnchainOfferTxMessage{{
			Destination: market,
			Value:       req.ExpectedAmount,
			Mode:        0,
			Body:        body.ToBOC(),
		}},
	}, nil
}

func (r *Router) onPaymentsUpdateStarGiftOnchainPrice(ctx context.Context, req *tg.PaymentsUpdateStarGiftOnchainPriceRequest) (any, error) {
	userID, err := r.onchainRequester(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil || req.Slug == "" {
		return nil, starGiftInvalidErr()
	}
	if req.Amount <= 0 {
		return nil, starsAmountInvalidErr()
	}
	_, market := r.onchainGiftMarket()
	if market == "" {
		return nil, starGiftOnchainUnavailableErr()
	}
	gift, itemAddress, err := r.onchainGift(ctx, req.Slug)
	if err != nil {
		return nil, err
	}
	if !r.onchainGiftOwnedBy(ctx, userID, gift) {
		return nil, starGiftInvalidErr()
	}
	item, err := ton.ParseAddress(itemAddress)
	if err != nil {
		return nil, starGiftOnchainUnavailableErr()
	}
	// This method is the only listing entry point: with no live listing it
	// builds a list body (fixed-price), otherwise it changes the price. A
	// marketplace read error fails closed rather than risking a duplicate
	// listing.
	sale, found, err := r.onchainGiftMarketSale(ctx, itemAddress)
	if err != nil {
		return nil, starGiftOnchainUnavailableErr()
	}
	if found && sale.Listed {
		body, err := ton.BuildGiftSaleUpdatePriceBody(r.giftMarketQueryID(), item, req.Amount)
		if err != nil {
			return nil, starGiftOnchainUnavailableErr()
		}
		return &tg.PaymentsStarGiftOnchainSalePayload{
			NftAddress: gift.GiftAddress,
			Amount:     req.Amount,
			Payload:    body.ToBOC(),
		}, nil
	}
	body, err := ton.BuildGiftSaleListBody(r.giftMarketQueryID(), item, req.Amount, true)
	if err != nil {
		return nil, starGiftOnchainUnavailableErr()
	}
	return &tg.PaymentsStarGiftOnchainSalePayload{
		NftAddress: gift.GiftAddress,
		Amount:     req.Amount,
		Payload:    body.ToBOC(),
	}, nil
}

func (r *Router) onPaymentsCancelStarGiftOnchainSale(ctx context.Context, req *tg.PaymentsCancelStarGiftOnchainSaleRequest) (any, error) {
	userID, err := r.onchainRequester(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil || req.Slug == "" {
		return nil, starGiftInvalidErr()
	}
	_, market := r.onchainGiftMarket()
	if market == "" {
		return nil, starGiftOnchainUnavailableErr()
	}
	gift, itemAddress, err := r.onchainGift(ctx, req.Slug)
	if err != nil {
		return nil, err
	}
	if !r.onchainGiftOwnedBy(ctx, userID, gift) {
		return nil, starGiftInvalidErr()
	}
	item, err := ton.ParseAddress(itemAddress)
	if err != nil {
		return nil, starGiftOnchainUnavailableErr()
	}
	body, err := ton.BuildGiftSaleCancelBody(r.giftMarketQueryID(), item)
	if err != nil {
		return nil, starGiftOnchainUnavailableErr()
	}
	return &tg.PaymentsStarGiftOnchainSalePayload{
		NftAddress: gift.GiftAddress,
		Amount:     gift.ResaleTONAmount(),
		Payload:    body.ToBOC(),
	}, nil
}

func (r *Router) onPaymentsSendStarGiftOnchainOffer(ctx context.Context, req *tg.PaymentsSendStarGiftOnchainOfferRequest) (any, error) {
	userID, err := r.onchainRequester(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil || req.Slug == "" {
		return nil, starGiftInvalidErr()
	}
	if req.Amount <= 0 {
		return nil, starsAmountInvalidErr()
	}
	if req.Duration <= 0 || req.RandomID == 0 {
		return nil, inputRequestInvalidErr()
	}
	_, market := r.onchainGiftMarket()
	if market == "" {
		return nil, starGiftOnchainUnavailableErr()
	}
	gift, itemAddress, err := r.onchainGift(ctx, req.Slug)
	if err != nil {
		return nil, err
	}
	if r.onchainGiftOwnedBy(ctx, userID, gift) {
		return nil, starGiftInvalidErr()
	}
	// Build the marketplace body first: persisting a service message before a
	// bad address is validated would leave an orphan offer message.
	item, err := ton.ParseAddress(itemAddress)
	if err != nil {
		return nil, starGiftOnchainUnavailableErr()
	}
	offerID := req.RandomID
	body, err := ton.BuildGiftOfferBody(r.giftMarketQueryID(), item, req.Amount, uint32(req.Duration), offerID)
	if err != nil {
		return nil, starGiftOnchainUnavailableErr()
	}
	// Announce the offer as a service message so the client learns its message
	// id (offer_msg_id). An exported gift has no owner peer (ownership is on
	// chain), so the seller is resolved from the gift's on-chain owner address
	// through the wallet bindings; an unbound owner gets no service message.
	if store, ok := r.deps.Gifts.(onchainGiftOfferStore); ok {
		if sellerID, found := r.onchainSellerUser(ctx, gift.OwnerAddress); found && sellerID != userID {
			if _, err := store.SendOnchainOffer(ctx, domain.StarGiftOfferRequest{
				BuyerUserID: userID, Owner: domain.Peer{Type: domain.PeerTypeUser, ID: sellerID}, Slug: req.Slug,
				Price:    domain.StarGiftAmount{Currency: domain.StarGiftCurrencyTON, Amount: req.Amount},
				Duration: req.Duration, RandomID: req.RandomID, OfferID: req.RandomID, OfferAddress: market,
				Date:            int(r.clock.Now().Unix()),
				OriginAuthKeyID: rawAuthKeyIDForOrigin(ctx),
				OriginSessionID: sessionIDOrZero(ctx),
			}); err != nil {
				return nil, starGiftLifecycleErr(err)
			}
		}
	}
	expiresAt := int(r.clock.Now().Unix()) + req.Duration
	return &tg.PaymentsStarGiftOnchainOfferTx{
		OfferID:      offerID,
		OfferAddress: market,
		ExpiresAt:    expiresAt,
		Message: tg.PaymentsStarGiftOnchainOfferTxMessage{
			Destination: market,
			Value:       req.Amount,
			Mode:        0,
			Body:        body.ToBOC(),
		},
	}, nil
}

func (r *Router) onPaymentsAcceptStarGiftOnchainOffer(ctx context.Context, req *tg.PaymentsAcceptStarGiftOnchainOfferRequest) (any, error) {
	if req == nil {
		return nil, messageIDInvalidErr()
	}
	return r.onPaymentsGiftOfferAction(ctx, ton.GiftMarketAcceptOfferOp, req.OfferMsgID)
}

func (r *Router) onPaymentsCancelStarGiftOnchainOffer(ctx context.Context, req *tg.PaymentsCancelStarGiftOnchainOfferRequest) (any, error) {
	if req == nil {
		return nil, messageIDInvalidErr()
	}
	return r.onPaymentsGiftOfferAction(ctx, ton.GiftMarketCancelOfferOp, req.OfferMsgID)
}

// onPaymentsGiftOfferAction builds the accept/cancel transaction for an offered
// item. Both are read-only lookups: the returned transaction still has to be
// signed and submitted, so the offer row stays pending and a lost or abandoned
// transaction can be retried. The row is advanced to a terminal state only by a
// decline (no signing step) or, eventually, by chain reconciliation.
func (r *Router) onPaymentsGiftOfferAction(ctx context.Context, op uint32, offerMsgID int) (any, error) {
	userID, err := r.onchainRequester(ctx)
	if err != nil {
		return nil, err
	}
	if offerMsgID <= 0 {
		return nil, messageIDInvalidErr()
	}
	_, market := r.onchainGiftMarket()
	if market == "" {
		return nil, starGiftOnchainUnavailableErr()
	}
	// Accept and cancel return a transaction the client signs, so the lookup is
	// read-only and retryable; the store is the only place that knows the offer
	// id behind an offer message id.
	offer, found := r.onchainOfferByMessage(ctx, userID, offerMsgID, false)
	if !found {
		return nil, starGiftInvalidErr()
	}
	// The store lookup matches either participant; each action belongs to one
	// side, so a buyer cannot ask for the seller's accept payload (and pay gas
	// to have it rejected) or vice versa.
	switch op {
	case ton.GiftMarketAcceptOfferOp:
		if !(offer.Owner.Type == domain.PeerTypeUser && offer.Owner.ID == userID) {
			return nil, starGiftOwnerInvalidErr()
		}
	case ton.GiftMarketCancelOfferOp:
		if offer.BuyerUserID != userID {
			return nil, starGiftOwnerInvalidErr()
		}
	}
	item, err := ton.ParseAddress(offer.Gift.GiftAddress)
	if err != nil {
		return nil, starGiftOnchainUnavailableErr()
	}
	body, err := ton.BuildGiftOfferActionBody(op, r.giftMarketQueryID(), item, offer.OfferID)
	if err != nil {
		return nil, starGiftOnchainUnavailableErr()
	}
	return &tg.PaymentsStarGiftOnchainOfferTx{
		OfferID:      offer.OfferID,
		OfferAddress: market,
		Message: tg.PaymentsStarGiftOnchainOfferTxMessage{
			Destination: market,
			Mode:        0,
			Body:        body.ToBOC(),
		},
	}, nil
}

// onchainOfferByMessage maps an offer's service-message id (offer_msg_id) to the
// offer the store knows, scoped to either participant. decline=true advances the
// row to declined (no signing step); accept/cancel are read-only. found=false
// when no store is wired or the message is not a resolvable on-chain offer.
func (r *Router) onchainOfferByMessage(ctx context.Context, userID int64, offerMsgID int, decline bool) (domain.StarGiftOffer, bool) {
	store, ok := r.deps.Gifts.(onchainGiftOfferStore)
	if !ok {
		return domain.StarGiftOffer{}, false
	}
	res, err := store.ResolveOnchainOffer(ctx, domain.StarGiftResolveOfferRequest{
		ActorUserID: userID, OfferMsgID: offerMsgID, Decline: decline, Date: int(r.clock.Now().Unix()),
		OriginAuthKeyID: rawAuthKeyIDForOrigin(ctx), OriginSessionID: sessionIDOrZero(ctx),
	})
	if err != nil || res.Offer.Gift.GiftAddress == "" || res.Offer.OfferID <= 0 {
		return domain.StarGiftOffer{}, false
	}
	return res.Offer, true
}

func (r *Router) onPaymentsDeclineStarGiftOnchainOffer(ctx context.Context, req *tg.PaymentsDeclineStarGiftOnchainOfferRequest) (any, error) {
	userID, err := r.onchainRequester(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil || req.OfferMsgID <= 0 {
		return nil, messageIDInvalidErr()
	}
	_, market := r.onchainGiftMarket()
	if market == "" {
		return nil, starGiftOnchainUnavailableErr()
	}
	// A decline has no signed transaction, so the store advances the offer to
	// declined for the seller. The marketplace is not notified: the service
	// message is the seller's decision record. The role is checked before the
	// mutation so a buyer cannot hide a live offer from the seller.
	offer, found := r.onchainOfferByMessage(ctx, userID, req.OfferMsgID, false)
	if !found {
		return nil, starGiftInvalidErr()
	}
	if !(offer.Owner.Type == domain.PeerTypeUser && offer.Owner.ID == userID) {
		return nil, starGiftOwnerInvalidErr()
	}
	if _, found := r.onchainOfferByMessage(ctx, userID, req.OfferMsgID, true); !found {
		return nil, starGiftInvalidErr()
	}
	return &tg.Updates{
		Updates: []tg.UpdateClass{},
		Users:   []tg.UserClass{},
		Chats:   []tg.ChatClass{},
		Date:    int(r.clock.Now().Unix()),
		Seq:     0,
	}, nil
}

// onPaymentsWithdrawStarsRevenueToWallet withdraws a channel's Stars (or TON)
// revenue straight into the creator's wallet. It is the wallet-direct
// counterpart of payments.getStarsRevenueWithdrawalUrl: instead of issuing a
// bearer URL it debits the channel and credits the creator in one transaction,
// authenticated like that method with a one-use account.getTmpPassword proof,
// the same password/session-freshness gates and an Authorization check.
func (r *Router) onPaymentsWithdrawStarsRevenueToWallet(ctx context.Context, req *tg.PaymentsWithdrawStarsRevenueToWalletRequest) (any, error) {
	if req == nil || req.Peer == nil {
		return nil, peerIDInvalidErr()
	}
	userID, authorized, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	if !authorized || userID == 0 {
		return nil, authKeyUnregisteredErr()
	}
	withdrawer, ok := r.deps.Gifts.(channelRevenueWalletWithdrawer)
	if !ok {
		return nil, tgerr.New(400, "STARS_REVENUE_WITHDRAWAL_UNAVAILABLE")
	}
	if r.deps.Account == nil || r.deps.Auth == nil {
		return nil, tgerr.New(400, "STARS_REVENUE_WITHDRAWAL_UNAVAILABLE")
	}
	passwordState, err := r.deps.Account.RevenueWithdrawalPasswordState(ctx, userID)
	if err != nil {
		return nil, internalErr()
	}
	if !passwordState.HasPassword {
		return nil, tgerr.New(400, "PASSWORD_MISSING")
	}
	authKeyID, ok := AuthKeyIDFrom(ctx)
	if !ok || authKeyID == ([8]byte{}) {
		return nil, authKeyUnregisteredErr()
	}
	now := r.clock.Now()
	// ConsumeTmpPassword, not CheckTmpPassword: the proof is single-use, so a
	// captured request cannot be replayed against the ledger.
	if err := r.deps.Account.ConsumeTmpPassword(ctx, userID, authKeyID, req.TmpPassword, now); err != nil {
		return nil, passwordErr(err)
	}
	if wait := revenueWithdrawalFreshWait(passwordState.PasswordChangedAt, now); wait < 0 {
		return nil, internalErr()
	} else if wait > 0 {
		return nil, tgerr.New(400, fmt.Sprintf("PASSWORD_TOO_FRESH_%d", wait))
	}
	authorization, found, err := r.deps.Auth.Authorization(ctx, authKeyID)
	if err != nil {
		return nil, internalErr()
	}
	if !found || authorization.AuthKeyID != authKeyID || authorization.UserID != userID || authorization.PasswordPending {
		return nil, authKeyUnregisteredErr()
	}
	if wait := revenueWithdrawalFreshWait(authorization.CreatedAt, now); wait < 0 {
		return nil, internalErr()
	} else if wait > 0 {
		return nil, tgerr.New(400, fmt.Sprintf("SESSION_TOO_FRESH_%d", wait))
	}
	owner, err := r.checkedDomainPeerFromInputPeer(ctx, userID, req.Peer)
	if err != nil {
		return nil, err
	}
	if owner.Type != domain.PeerTypeChannel || r.deps.Channels == nil {
		return nil, peerIDInvalidErr()
	}
	view, err := r.deps.Channels.ResolveChannel(ctx, userID, owner.ID)
	if err != nil {
		return nil, channelInvalidErr(err)
	}
	if view.Self.Role != domain.ChannelRoleCreator || view.Channel.CreatorUserID != userID {
		return nil, tgerr.New(400, "CHAT_ADMIN_REQUIRED")
	}
	currency := domain.ChannelRevenueStars
	if req.GetTon() {
		currency = domain.ChannelRevenueTON
	}
	amount := int64(0)
	if value, hasAmount := req.GetAmount(); hasAmount {
		if value <= 0 {
			return nil, starsAmountInvalidErr()
		}
		amount = value
	}
	if _, err := withdrawer.WithdrawChannelRevenueToWallet(ctx, domain.ChannelRevenueWalletWithdrawalRequest{
		ChannelID: owner.ID, CreatorUserID: userID, Currency: currency, Amount: amount,
		Date: int(now.Unix()),
	}); err != nil {
		switch {
		case errors.Is(err, domain.ErrChannelRevenueInsufficient):
			return nil, balanceTooLowErr()
		case errors.Is(err, domain.ErrChannelRevenueWithdrawalInvalid):
			return nil, starsAmountInvalidErr()
		default:
			return nil, tgerr.New(400, "STARS_REVENUE_WITHDRAWAL_UNAVAILABLE")
		}
	}
	return true, nil
}
