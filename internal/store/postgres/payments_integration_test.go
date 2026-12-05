package postgres

import (
	"context"
	"fmt"
	"testing"
	"time"

	"telesrv/internal/domain"
)

func TestPaymentIntentStorePostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	store := NewPaymentIntentStore(pool)

	token := fmt.Sprintf("itest-%d", time.Now().UnixNano())
	now := int(time.Now().Unix())
	intent := domain.PaymentIntent{
		Token: token, FormID: 4242, BuyerUserID: 9001, Product: domain.PaymentProductStarsTopup,
		Provider: "cryptobot", DisplayCurrency: "USD", DisplayAmount: 500,
		ChargeCurrency: "USD", ChargeAmount: "5.00",
		Status: domain.PaymentIntentPending, CreatedAt: now, ExpiresAt: now + 600,
	}
	if _, err := store.CreatePaymentIntent(ctx, intent); err != nil {
		t.Fatalf("CreatePaymentIntent: %v", err)
	}
	// A duplicate token must be rejected.
	if _, err := store.CreatePaymentIntent(ctx, intent); err == nil {
		t.Fatal("expected duplicate token error")
	}

	got, found, err := store.PaymentIntentByToken(ctx, token)
	if err != nil || !found {
		t.Fatalf("PaymentIntentByToken: found=%v err=%v", found, err)
	}
	if got.FormID != 4242 || got.BuyerUserID != 9001 || got.Status != domain.PaymentIntentPending {
		t.Fatalf("unexpected intent: %+v", got)
	}

	if err := store.AttachPaymentIntentProvider(ctx, token, "cryptobot", "inv-777", "https://pay.example/inv-777", "", now+3600); err != nil {
		t.Fatalf("AttachPaymentIntentProvider: %v", err)
	}

	paid, transitioned, err := store.MarkPaymentIntentPaid(ctx, "cryptobot", "inv-777", now+1)
	if err != nil {
		t.Fatalf("MarkPaymentIntentPaid: %v", err)
	}
	if !transitioned || paid.Status != domain.PaymentIntentPaid {
		t.Fatalf("first mark should transition: transitioned=%v intent=%+v", transitioned, paid)
	}
	// A replayed callback must not transition again.
	again, transitioned, err := store.MarkPaymentIntentPaid(ctx, "cryptobot", "inv-777", now+2)
	if err != nil {
		t.Fatalf("replay MarkPaymentIntentPaid: %v", err)
	}
	if transitioned || again.Status != domain.PaymentIntentPaid {
		t.Fatalf("replay should be a no-op: transitioned=%v intent=%+v", transitioned, again)
	}

	byProvider, found, err := store.PaymentIntentByProvider(ctx, "cryptobot", "inv-777")
	if err != nil || !found || byProvider.Token != token {
		t.Fatalf("PaymentIntentByProvider: found=%v err=%v intent=%+v", found, err, byProvider)
	}

	// A wallet_topup intent persists the server-derived crypto_amount_nanoton
	// and reads it back verbatim for settlement.
	topupToken := fmt.Sprintf("itest-topup-%d", time.Now().UnixNano())
	topup := domain.PaymentIntent{
		Token: topupToken, BuyerUserID: 9001, Product: domain.PaymentProductWalletTopup,
		Provider: "cryptobot", DisplayCurrency: "USD", DisplayAmount: 2000,
		ChargeCurrency: "USD", ChargeAmount: "20.00", CryptoAmountNanoton: 5_000_000_000,
		Status: domain.PaymentIntentPending, CreatedAt: now, ExpiresAt: now + 600,
	}
	if _, err := store.CreatePaymentIntent(ctx, topup); err != nil {
		t.Fatalf("CreatePaymentIntent(wallet_topup): %v", err)
	}
	gotTopup, found, err := store.PaymentIntentByToken(ctx, topupToken)
	if err != nil || !found {
		t.Fatalf("PaymentIntentByToken(wallet_topup): found=%v err=%v", found, err)
	}
	if gotTopup.CryptoAmountNanoton != 5_000_000_000 || gotTopup.Product != domain.PaymentProductWalletTopup {
		t.Fatalf("wallet_topup intent = %+v", gotTopup)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM payment_intents WHERE token=$1`, topupToken) })
}

// CreditWalletTon is the on-ramp settlement seam: it credits the internal TON
// wallet and records a top-up transaction.
func TestCreditWalletTonPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	suffix := randomSuffix(t)
	users := NewUserStore(pool)
	user := createTestUser(t, ctx, users, "+1891"+suffix+"01", "WalletTopup", "")
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM ton_transactions WHERE user_id=$1`, user.ID)
		_, _ = pool.Exec(ctx, `DELETE FROM ton_balances WHERE user_id=$1`, user.ID)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, user.ID)
	})

	lifecycle := NewStarGiftLifecycleStore(pool, nil, 0)
	now := int(time.Now().Unix())
	balance, err := lifecycle.CreditWalletTon(ctx, user.ID, 5_000_000_000, "intent-a", now)
	if err != nil || balance != 5_000_000_000 {
		t.Fatalf("CreditWalletTon = %d err=%v", balance, err)
	}
	// Replaying the same command key (a reconciler retry) is a no-op.
	if replay, err := lifecycle.CreditWalletTon(ctx, user.ID, 5_000_000_000, "intent-a", now+1); err != nil || replay != 5_000_000_000 {
		t.Fatalf("replayed CreditWalletTon = %d err=%v, want 5000000000", replay, err)
	}
	again, err := lifecycle.CreditWalletTon(ctx, user.ID, 1_000_000_000, "intent-b", now+2)
	if err != nil || again != 6_000_000_000 {
		t.Fatalf("second CreditWalletTon = %d err=%v", again, err)
	}
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM ton_transactions WHERE user_id=$1 AND reason=$2`,
		user.ID, string(domain.StarsReasonTopup)).Scan(&rows); err != nil || rows != 2 {
		t.Fatalf("ton_transactions topup rows = %d err=%v, want 2", rows, err)
	}
	if _, err := lifecycle.CreditWalletTon(ctx, user.ID, 0, "intent-c", now+3); err == nil {
		t.Fatal("CreditWalletTon accepted a zero amount")
	}
	if _, err := lifecycle.CreditWalletTon(ctx, user.ID, 1, "", now+3); err == nil {
		t.Fatal("CreditWalletTon accepted an empty command key")
	}
}
