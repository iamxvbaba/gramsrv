package bots

import (
	"context"
	"testing"

	"telesrv/internal/domain"
	"telesrv/internal/store"
	"telesrv/internal/store/memory"
)

// linkPaymentStore embeds a real MessageStore and overrides just the link
// payment methods, proving that Service routes through the MessageStore
// capability (the production wiring) rather than carrying its own stub.
type linkPaymentStore struct {
	store.MessageStore
	paidLinkID int64
	paidPayer  int64
	refunded   string
}

func (s *linkPaymentStore) PayBotInvoiceLink(_ context.Context, linkID, payerID int64, _ int) (domain.SendPrivateTextResult, error) {
	s.paidLinkID, s.paidPayer = linkID, payerID
	return domain.SendPrivateTextResult{}, nil
}

func (s *linkPaymentStore) RefundBotInvoiceLink(_ context.Context, _, _ int64, chargeID string, _ int) error {
	s.refunded = chargeID
	return nil
}

func TestServiceDelegatesLinkInvoicePayments(t *testing.T) {
	users := memory.NewUserStore()
	botStore := memory.NewBotStore(users)
	msgStore := &linkPaymentStore{MessageStore: memory.NewMessageStore(memory.NewDialogStore())}
	svc := NewService(users, botStore, msgStore)

	if _, err := svc.PayBotInvoiceLink(context.Background(), 7, 42, 100); err != nil {
		t.Fatalf("PayBotInvoiceLink: %v", err)
	}
	if msgStore.paidLinkID != 7 || msgStore.paidPayer != 42 {
		t.Fatalf("delegation missed: id=%d payer=%d", msgStore.paidLinkID, msgStore.paidPayer)
	}
	if err := svc.RefundBotInvoiceLink(context.Background(), 1, 42, "botinvlink-7", 101); err != nil {
		t.Fatalf("RefundBotInvoiceLink: %v", err)
	}
	if msgStore.refunded != "botinvlink-7" {
		t.Fatalf("refund delegation missed: %q", msgStore.refunded)
	}
}

var _ store.BotInvoiceLinkPayments = (*Service)(nil)
