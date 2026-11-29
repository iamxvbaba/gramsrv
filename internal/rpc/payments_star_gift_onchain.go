package rpc

import (
	"context"
	"errors"
	"time"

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

func giftMarketQueryID() uint64 {
	return uint64(time.Now().UnixNano())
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
	_, itemAddress, err := r.onchainGift(ctx, req.Slug)
	if err != nil {
		return nil, err
	}
	item, err := ton.ParseAddress(itemAddress)
	if err != nil {
		return nil, starGiftOnchainUnavailableErr()
	}
	body, err := ton.BuildGiftBuyBody(giftMarketQueryID(), item, req.ExpectedAmount)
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
	if _, err := r.onchainRequester(ctx); err != nil {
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
	item, err := ton.ParseAddress(itemAddress)
	if err != nil {
		return nil, starGiftOnchainUnavailableErr()
	}
	body, err := ton.BuildGiftSaleUpdatePriceBody(giftMarketQueryID(), item, req.Amount)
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
	if _, err := r.onchainRequester(ctx); err != nil {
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
	item, err := ton.ParseAddress(itemAddress)
	if err != nil {
		return nil, starGiftOnchainUnavailableErr()
	}
	body, err := ton.BuildGiftSaleCancelBody(giftMarketQueryID(), item)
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
	// Announce the offer as a service message so the client learns its message
	// id (offer_msg_id). An exported gift has no owner peer (ownership is on
	// chain), so the recipient is its hosting profile when that is a user.
	recipient := gift.Owner
	if recipient.Type != domain.PeerTypeUser {
		recipient = gift.Host
	}
	if store, ok := r.deps.Gifts.(onchainGiftOfferStore); ok && recipient.Type == domain.PeerTypeUser && recipient.ID != userID {
		if _, err := store.SendOnchainOffer(ctx, domain.StarGiftOfferRequest{
			BuyerUserID: userID, Owner: recipient, Slug: req.Slug,
			Price:    domain.StarGiftAmount{Currency: domain.StarGiftCurrencyTON, Amount: req.Amount},
			Duration: req.Duration, RandomID: req.RandomID, OfferID: req.RandomID, OfferAddress: market,
			Date:            int(r.clock.Now().Unix()),
			OriginAuthKeyID: rawAuthKeyIDForOrigin(ctx),
			OriginSessionID: sessionIDOrZero(ctx),
		}); err != nil {
			return nil, starGiftLifecycleErr(err)
		}
	}
	item, err := ton.ParseAddress(itemAddress)
	if err != nil {
		return nil, starGiftOnchainUnavailableErr()
	}
	offerID := req.RandomID
	body, err := ton.BuildGiftOfferBody(giftMarketQueryID(), item, req.Amount, uint32(req.Duration), offerID)
	if err != nil {
		return nil, starGiftOnchainUnavailableErr()
	}
	expiresAt := int(time.Now().Unix()) + req.Duration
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

func (r *Router) onPaymentsGiftOfferAction(ctx context.Context, op uint32, offerMsgID int) (any, error) {
	userID, err := r.onchainRequester(ctx)
	if err != nil {
		return nil, err
	}
	if offerMsgID <= 0 {
		return nil, messageIDInvalidErr()
	}
	marketChain, market := r.onchainGiftMarket()
	if market == "" || marketChain == nil {
		return nil, starGiftOnchainUnavailableErr()
	}
	itemAddress, resolvedOfferID, resolved := r.resolveOnchainOfferByMessage(ctx, userID, offerMsgID)
	if !resolved {
		offer, found, err := marketChain.GiftOffer(ctx, int64(offerMsgID))
		if err != nil {
			return nil, starGiftOnchainUnavailableErr()
		}
		if !found {
			return nil, starGiftInvalidErr()
		}
		itemAddress, resolvedOfferID = offer.ItemAddress, offer.OfferID
	}
	item, err := ton.ParseAddress(itemAddress)
	if err != nil {
		return nil, starGiftOnchainUnavailableErr()
	}
	body, err := ton.BuildGiftOfferActionBody(op, giftMarketQueryID(), item, resolvedOfferID)
	if err != nil {
		return nil, starGiftOnchainUnavailableErr()
	}
	return &tg.PaymentsStarGiftOnchainOfferTx{
		OfferID:      resolvedOfferID,
		OfferAddress: market,
		Message: tg.PaymentsStarGiftOnchainOfferTxMessage{
			Destination: market,
			Mode:        0,
			Body:        body.ToBOC(),
		},
	}, nil
}

// resolveOnchainOfferByMessage maps an offer's service-message id (offer_msg_id)
// to the offered item and the marketplace offer id, using the gift-offer store.
// It reports false when no store is wired or the message is not an on-chain
// offer, so callers can fall back to a marketplace read.
func (r *Router) resolveOnchainOfferByMessage(ctx context.Context, userID int64, offerMsgID int) (string, int64, bool) {
	store, ok := r.deps.Gifts.(onchainGiftOfferStore)
	if !ok {
		return "", 0, false
	}
	res, err := store.ResolveOnchainOffer(ctx, domain.StarGiftResolveOfferRequest{
		OwnerUserID: userID, OfferMsgID: offerMsgID, Date: int(r.clock.Now().Unix()),
		OriginAuthKeyID: rawAuthKeyIDForOrigin(ctx), OriginSessionID: sessionIDOrZero(ctx),
	})
	if err != nil || res.Offer.Gift.GiftAddress == "" {
		return "", 0, false
	}
	return res.Offer.Gift.GiftAddress, res.Offer.OfferID, true
}

func (r *Router) onPaymentsDeclineStarGiftOnchainOffer(ctx context.Context, req *tg.PaymentsDeclineStarGiftOnchainOfferRequest) (any, error) {
	userID, err := r.onchainRequester(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil || req.OfferMsgID <= 0 {
		return nil, messageIDInvalidErr()
	}
	marketChain, market := r.onchainGiftMarket()
	if market == "" || marketChain == nil {
		return nil, starGiftOnchainUnavailableErr()
	}
	if _, _, resolved := r.resolveOnchainOfferByMessage(ctx, userID, req.OfferMsgID); !resolved {
		if _, found, err := marketChain.GiftOffer(ctx, int64(req.OfferMsgID)); err != nil {
			return nil, starGiftOnchainUnavailableErr()
		} else if !found {
			return nil, starGiftInvalidErr()
		}
	}
	// The decline itself is applied by the marketplace when the signed message
	// is submitted; the RPC acknowledges the transition with an empty update
	// container, exactly like the other Bool/pts-less marketplace bindings.
	return &tg.Updates{
		Updates: []tg.UpdateClass{},
		Users:   []tg.UserClass{},
		Chats:   []tg.ChatClass{},
		Date:    int(time.Now().Unix()),
		Seq:     0,
	}, nil
}

// onPaymentsWithdrawStarsRevenueToWallet withdraws a channel's Stars (or TON)
// revenue straight into the creator's wallet. It is the wallet-direct
// counterpart of payments.getStarsRevenueWithdrawalUrl: instead of issuing a
// bearer URL it debits the channel and credits the creator in one transaction,
// authenticated with a one-use account.getTmpPassword proof.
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
	if r.deps.Account == nil {
		return nil, tgerr.New(400, "TMP_PASSWORD_INVALID")
	}
	authKeyID, ok := AuthKeyIDFrom(ctx)
	if !ok || authKeyID == ([8]byte{}) {
		return nil, authKeyUnregisteredErr()
	}
	if len(req.TmpPassword) == 0 || r.deps.Account.CheckTmpPassword(ctx, userID, authKeyID, req.TmpPassword, r.clock.Now()) != nil {
		return nil, tgerr.New(400, "TMP_PASSWORD_INVALID")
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
		Date: int(r.clock.Now().Unix()),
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
