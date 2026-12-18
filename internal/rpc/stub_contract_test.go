package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/bin"
	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"github.com/iamxvbaba/td/tlprofile"
	"go.uber.org/zap/zaptest"
)

// TestIntentionalStubContracts pins the explicit "do not fake" answers so a
// later change cannot silently turn them into successful emulation.
func TestIntentionalStubContracts(t *testing.T) {
	ctx := WithUserID(context.Background(), 7001)
	router := New(Config{DC: 2, IP: "127.0.0.1", Port: 2398}, Deps{}, zaptest.NewLogger(t), clock.System)

	// test.* stays unimplemented in production: it must fall through to the
	// compatibility trace rather than emulate a test server.
	for name, request := range map[string]bin.Encoder{
		"test.useError":        &tg.TestUseErrorRequest{},
		"test.useConfigSimple": &tg.TestUseConfigSimpleRequest{},
	} {
		var body bin.Buffer
		if err := request.Encode(&body); err != nil {
			t.Fatalf("encode %s: %v", name, err)
		}
		admitted, err := router.AdmitUnprofiled(&body, tlprofile.Limits{})
		if err != nil {
			t.Fatalf("admit %s: %v", name, err)
		}
		if _, _, err := router.DispatchAdmitted(ctx, [8]byte{1}, 1, 0, 0, admitted); !tgerr.Is(err, "NOT_IMPLEMENTED") {
			t.Fatalf("%s err = %v, want NOT_IMPLEMENTED", name, err)
		}
	}

	if ok, err := router.onPaymentsCanPurchaseStore(ctx, &tg.PaymentsCanPurchaseStoreRequest{}); err != nil || ok {
		t.Fatalf("canPurchaseStore = %v,%v, want false,nil", ok, err)
	}
	if _, err := router.onPaymentsAssignPlayMarketTransaction(ctx, &tg.PaymentsAssignPlayMarketTransactionRequest{}); !tgerr.Is(err, "STORE_PAYMENT_UNAVAILABLE") {
		t.Fatalf("assignPlayMarketTransaction err = %v, want STORE_PAYMENT_UNAVAILABLE", err)
	}
}
