package rpc

import (
	"context"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"github.com/iamxvbaba/td/tlprofile"
)

// Layer 234 adds the onchain collectible-gift marketplace plus wallet-direct
// Stars revenue withdrawal. Those flows hand the client a signed TON
// transaction payload (gasless message, NFT/contract address, escrow body) that
// only a TON relayer with deployed marketplace contracts can build; this
// self-hosted deployment has no onchain transaction backend. The methods are
// therefore registered and fully input-validated but fail closed with a scoped
// error, so a Layer 234 client sees a stable, non-retryable boundary instead of
// the generic unhandled-RPC trace.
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
	return nil, starGiftOnchainUnavailableErr()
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
	return nil, starGiftOnchainUnavailableErr()
}

func (r *Router) onPaymentsCancelStarGiftOnchainSale(ctx context.Context, req *tg.PaymentsCancelStarGiftOnchainSaleRequest) (any, error) {
	if _, err := r.onchainRequester(ctx); err != nil {
		return nil, err
	}
	if req == nil || req.Slug == "" {
		return nil, starGiftInvalidErr()
	}
	return nil, starGiftOnchainUnavailableErr()
}

func (r *Router) onPaymentsSendStarGiftOnchainOffer(ctx context.Context, req *tg.PaymentsSendStarGiftOnchainOfferRequest) (any, error) {
	if _, err := r.onchainRequester(ctx); err != nil {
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
	return nil, starGiftOnchainUnavailableErr()
}

func (r *Router) onPaymentsAcceptStarGiftOnchainOffer(ctx context.Context, req *tg.PaymentsAcceptStarGiftOnchainOfferRequest) (any, error) {
	if _, err := r.onchainRequester(ctx); err != nil {
		return nil, err
	}
	if req == nil || req.OfferMsgID <= 0 {
		return nil, messageIDInvalidErr()
	}
	return nil, starGiftOnchainUnavailableErr()
}

func (r *Router) onPaymentsDeclineStarGiftOnchainOffer(ctx context.Context, req *tg.PaymentsDeclineStarGiftOnchainOfferRequest) (any, error) {
	if _, err := r.onchainRequester(ctx); err != nil {
		return nil, err
	}
	if req == nil || req.OfferMsgID <= 0 {
		return nil, messageIDInvalidErr()
	}
	return nil, starGiftOnchainUnavailableErr()
}

func (r *Router) onPaymentsCancelStarGiftOnchainOffer(ctx context.Context, req *tg.PaymentsCancelStarGiftOnchainOfferRequest) (any, error) {
	if _, err := r.onchainRequester(ctx); err != nil {
		return nil, err
	}
	if req == nil || req.OfferMsgID <= 0 {
		return nil, messageIDInvalidErr()
	}
	return nil, starGiftOnchainUnavailableErr()
}

// onPaymentsWithdrawStarsRevenueToWallet is the wallet-direct counterpart of
// payments.getStarsRevenueWithdrawalUrl. It validates the same eligibility
// boundary, then reports the withdrawal as unavailable: this deployment issues
// the URL-based channel revenue withdrawal only and has no TON bridge that pays
// Stars revenue straight into the user's wallet.
func (r *Router) onPaymentsWithdrawStarsRevenueToWallet(ctx context.Context, req *tg.PaymentsWithdrawStarsRevenueToWalletRequest) (any, error) {
	userID, err := r.onchainRequester(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil || req.Peer == nil {
		return nil, peerIDInvalidErr()
	}
	if _, err := r.checkedDomainPeerFromInputPeer(ctx, userID, req.Peer); err != nil {
		return nil, err
	}
	if amount, hasAmount := req.GetAmount(); hasAmount && amount <= 0 {
		return nil, starsAmountInvalidErr()
	}
	if issuer, ok := r.deps.Gifts.(channelRevenueWithdrawalIssuer); !ok || !issuer.ChannelRevenueWithdrawalAvailable() {
		return nil, tgerr.New(400, "STARS_REVENUE_WITHDRAWAL_UNAVAILABLE")
	}
	return nil, tgerr.New(400, "STARS_REVENUE_WITHDRAWAL_UNAVAILABLE")
}
