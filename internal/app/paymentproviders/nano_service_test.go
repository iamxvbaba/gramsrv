package paymentproviders

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"testing"

	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

// The security guarantee end to end: a callback naming a known intent's raw
// amount settles nothing until the node shows that exact amount, and then
// ConfirmWebhook -> Check -> MarkPaymentIntentPaid settles that intent.
func TestNanoServiceConfirmWebhookSettlesOnlyOnChain(t *testing.T) {
	ctx := context.Background()
	node := &fakeNanoNode{}
	p := newTestNano(t, node, 7)
	store := memory.NewPaymentIntentStore()
	svc := newSvc(store, p, noopSettler{})
	intent := openIntent(t, svc)
	if _, ok := nanoRaw(intent.ProviderPaymentID); !ok {
		t.Fatalf("intent id %q is not a raw amount", intent.ProviderPaymentID)
	}
	callback := nodeCallback(t, nanoTestAccount(1), intent.ProviderPaymentID, false)

	// Forged: the id is known, but nothing of that amount reached the account.
	if err := svc.ConfirmWebhook(ctx, "nano", nil, callback); err != nil {
		t.Fatalf("forged callback: %v", err)
	}
	if after, _, _ := svc.PaymentIntentByToken(ctx, intent.Token); after.Paid() {
		t.Fatalf("forged callback settled the intent: %+v", after)
	}
	// A different amount on chain does not settle it either.
	node.mu.Lock()
	node.receivable = map[string]string{"HX": "10000000000000000000000000000001"}
	node.mu.Unlock()
	if err := svc.ConfirmWebhook(ctx, "nano", nil, callback); err != nil {
		t.Fatalf("other amount: %v", err)
	}
	if after, _, _ := svc.PaymentIntentByToken(ctx, intent.Token); after.Paid() {
		t.Fatalf("another amount settled the intent: %+v", after)
	}

	// The exact amount, confirmed on the node, settles it.
	node.mu.Lock()
	node.receivable = map[string]string{"HP": intent.ProviderPaymentID}
	node.mu.Unlock()
	if err := svc.ConfirmWebhook(ctx, "nano", nil, callback); err != nil {
		t.Fatalf("paid callback: %v", err)
	}
	if after, _, _ := svc.PaymentIntentByToken(ctx, intent.Token); !after.Paid() {
		t.Fatalf("paid intent not settled: %+v", after)
	}
}

// A node that cannot be read makes the webhook fail retryably (the web layer
// maps ErrPaymentUnavailable to 503), not as a malformed callback, and settles
// nothing.
func TestNanoServiceUnreadableNodeIsUnavailable(t *testing.T) {
	ctx := context.Background()
	node := &fakeNanoNode{}
	p := newTestNano(t, node, 7)
	svc := newSvc(memory.NewPaymentIntentStore(), p, noopSettler{})
	intent := openIntent(t, svc)
	callback := nodeCallback(t, nanoTestAccount(1), intent.ProviderPaymentID, false)
	node.mu.Lock()
	node.fail = "node down"
	node.mu.Unlock()
	err := svc.ConfirmWebhook(ctx, "nano", nil, callback)
	if !errors.Is(err, domain.ErrPaymentUnavailable) {
		t.Fatalf("unreadable node error = %v, want ErrPaymentUnavailable", err)
	}
	if after, _, _ := svc.PaymentIntentByToken(ctx, intent.Token); after.Paid() {
		t.Fatalf("unreadable node settled the intent: %+v", after)
	}
}

// A callback for an amount no intent was invoiced makes no node call at all.
func TestNanoServiceUnknownAmountSkipsNode(t *testing.T) {
	node := &fakeNanoNode{}
	p := newTestNano(t, node, 7)
	svc := newSvc(memory.NewPaymentIntentStore(), p, noopSettler{})
	openIntent(t, svc)
	node.mu.Lock()
	node.actions = nil
	node.mu.Unlock()
	cb := nodeCallback(t, nanoTestAccount(1), "10000000000000000000000000000003", false)
	if err := svc.ConfirmWebhook(context.Background(), "nano", nil, cb); err != nil {
		t.Fatalf("unknown amount: %v", err)
	}
	node.mu.Lock()
	defer node.mu.Unlock()
	if len(node.actions) != 0 {
		t.Fatalf("node called for an unknown amount: %v", node.actions)
	}
}

// Create never stores an id Check would refuse: at or above 2^128 raw is
// refused at checkout, and Create and Check share one validator.
func TestNanoRawBoundIsSharedByCreateAndCheck(t *testing.T) {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	max := new(big.Int).Sub(limit, big.NewInt(1)).String()
	if _, ok := nanoRaw(max); !ok {
		t.Fatalf("2^128-1 refused")
	}
	for _, bad := range []string{limit.String(), strings.Repeat("9", 39), strings.Repeat("9", 40)} {
		if _, ok := nanoRaw(bad); ok {
			t.Errorf("%s accepted", bad)
		}
	}

	node := &fakeNanoNode{}
	srvP := newTestNano(t, node, 1)
	tiny, err := NewNano(NanoConfig{Account: nanoTestAccount(1), NodeURL: srvP.nodeURL, Price: "0.000000001"})
	if err != nil {
		t.Fatalf("NewNano: %v", err)
	}
	tiny.tag = func() (uint64, error) { return 1, nil }
	if c, err := tiny.Create(context.Background(), ChargeRequest{Amount: "100"}); err == nil {
		t.Fatalf("1e41 raw invoice created: %+v", c)
	}
	// Every id Create does return is one Check accepts.
	c, err := tiny.Create(context.Background(), ChargeRequest{Amount: "0.01"})
	if err != nil {
		t.Fatalf("small invoice: %v", err)
	}
	if _, err := srvP.Check(context.Background(), c.ProviderPaymentID); err != nil {
		t.Fatalf("Check refused an id Create returned: %v", err)
	}
}

// A notifier that sends only the hex link (no link_as_account) still matches.
func TestNanoCallbackAcceptsHexLink(t *testing.T) {
	p := newTestNano(t, &fakeNanoNode{}, 1)
	body := func(link string) []byte {
		b, _ := json.Marshal(map[string]any{"amount": "10000000000000000000000000000007", "is_send": "true",
			"block": map[string]string{"subtype": "send", "link": link}})
		return b
	}
	cb, err := p.VerifyCallback(nil, body(strings.ToUpper(hex.EncodeToString(p.pubKey[:]))))
	if err != nil || !cb.Paid || cb.ProviderPaymentID != "10000000000000000000000000000007" {
		t.Fatalf("hex link: cb=%+v err=%v", cb, err)
	}
	other, _ := nanoDecodeAccount(nanoTestAccount(2))
	for _, link := range []string{hex.EncodeToString(other[:]), "zz", strings.Repeat("0", 63)} {
		if cb, err := p.VerifyCallback(nil, body(link)); err != nil || cb.Paid {
			t.Errorf("link %q: cb=%+v err=%v", link, cb, err)
		}
	}
}
