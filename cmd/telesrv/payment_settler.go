package main

import (
	"context"
	"fmt"
	"time"

	premiumapp "telesrv/internal/app/premium"
	"telesrv/internal/app/stars"
	"telesrv/internal/domain"
)

// paymentIntentSettler finalizes a provider-paid payment intent with no client
// session. It rebuilds the exact settlement command from the persisted form and
// replays it through the existing idempotent Stars/Premium settlement, so a
// checkout whose buyer never returned to the app is still credited exactly once.
type paymentIntentSettler struct {
	stars   *stars.Service
	premium *premiumapp.Service
	wallet  walletCreditor
	now     func() time.Time
}

// walletCreditor credits a settled wallet_topup into the buyer's internal TON
// wallet (the on-ramp settlement seam). It is idempotent on commandKey, so the
// reconciler can retry a credit whose settled mark was lost.
type walletCreditor interface {
	CreditWalletTon(ctx context.Context, userID, amountNanoton int64, commandKey string, date int) (int64, error)
}

func (s paymentIntentSettler) SettlePaidIntent(ctx context.Context, intent domain.PaymentIntent) error {
	now := int(s.now().Unix())
	switch intent.Product {
	case domain.PaymentProductStarsTopup, domain.PaymentProductStarsGift, domain.PaymentProductStarsGiveaway:
		if s.stars == nil {
			return fmt.Errorf("stars service unavailable")
		}
		form, found, err := s.stars.PurchaseForm(ctx, intent.FormID)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("stars purchase form %d not found", intent.FormID)
		}
		_, err = s.stars.Purchase(ctx, domain.StarsPurchaseRequest{StarsPurchaseForm: form, Date: now})
		return err
	case domain.PaymentProductPremium, domain.PaymentProductPremiumGift:
		if s.premium == nil {
			return fmt.Errorf("premium service unavailable")
		}
		form, found, err := s.premium.PaymentForm(ctx, intent.BuyerUserID, intent.FormID)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("premium payment form %d not found", intent.FormID)
		}
		_, err = s.premium.Purchase(ctx, domain.PremiumPurchaseRequest{
			BuyerUserID: form.BuyerUserID, FormID: form.ID, Kind: form.Kind,
			RecipientUserID: form.RecipientUserID, Months: form.Months,
			PlanVersion: form.PlanVersion, Message: form.Message,
			Date: now, CommandKey: fmt.Sprintf("premium:%d", form.ID),
		})
		return err
	case domain.PaymentProductWalletTopup:
		if s.wallet == nil {
			return fmt.Errorf("wallet creditor unavailable")
		}
		if intent.CryptoAmountNanoton <= 0 {
			return fmt.Errorf("wallet topup intent %q has no crypto amount", intent.Token)
		}
		_, err := s.wallet.CreditWalletTon(ctx, intent.BuyerUserID, intent.CryptoAmountNanoton, intent.Token, now)
		return err
	default:
		return fmt.Errorf("unknown payment product %q", intent.Product)
	}
}
