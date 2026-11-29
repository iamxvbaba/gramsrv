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

	if err := store.AttachPaymentIntentProvider(ctx, token, "cryptobot", "inv-777", "https://pay.example/inv-777", now+3600); err != nil {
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
}
