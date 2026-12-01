package main

import (
	"context"
	"testing"
	"time"

	"telesrv/internal/domain"
)

type fakeWalletCreditor struct {
	userID int64
	amount int64
	key    string
}

func (f *fakeWalletCreditor) CreditWalletTon(_ context.Context, userID, amountNanoton int64, commandKey string, _ int) (int64, error) {
	f.userID, f.amount, f.key = userID, amountNanoton, commandKey
	return amountNanoton, nil
}

// A paid wallet_topup intent credits the buyer's internal TON wallet through the
// Creditor seam, keyed by the intent token so a retry cannot double-credit.
func TestPaymentIntentSettlerWalletTopupCreditsWallet(t *testing.T) {
	creditor := &fakeWalletCreditor{}
	s := paymentIntentSettler{wallet: creditor, now: func() time.Time { return time.Unix(1_700_000_000, 0) }}
	err := s.SettlePaidIntent(context.Background(), domain.PaymentIntent{
		Token: "t", BuyerUserID: 42, Product: domain.PaymentProductWalletTopup, CryptoAmountNanoton: 700,
	})
	if err != nil {
		t.Fatalf("settle wallet topup: %v", err)
	}
	if creditor.userID != 42 || creditor.amount != 700 || creditor.key != "t" {
		t.Fatalf("credit = user %d amount %d key %q, want 42/700/t", creditor.userID, creditor.amount, creditor.key)
	}
}

// A wallet_topup intent without a creditor or a crypto amount fails closed so the
// reconciler retries rather than crediting a fictional amount.
func TestPaymentIntentSettlerWalletTopupFailsClosed(t *testing.T) {
	now := func() time.Time { return time.Unix(1_700_000_000, 0) }
	if err := (&paymentIntentSettler{now: now}).SettlePaidIntent(context.Background(), domain.PaymentIntent{
		Product: domain.PaymentProductWalletTopup, CryptoAmountNanoton: 1,
	}); err == nil {
		t.Fatal("wallet topup without a creditor was accepted")
	}
	if err := (&paymentIntentSettler{wallet: &fakeWalletCreditor{}, now: now}).SettlePaidIntent(context.Background(), domain.PaymentIntent{
		Product: domain.PaymentProductWalletTopup, CryptoAmountNanoton: 0,
	}); err == nil {
		t.Fatal("wallet topup without a crypto amount was accepted")
	}
}
