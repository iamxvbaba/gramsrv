package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/bin"
	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tlprofile"
	"go.uber.org/zap/zaptest"

	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

// dispatchWalletCanonicalRaw dispatches without decoding the result plan. It is
// used for vector-valued methods the test decoder cannot render.
func dispatchWalletCanonicalRaw(t *testing.T, r *Router, req bin.Object) (bin.Encoder, error) {
	t.Helper()
	ctx := WithAuthKeyID(WithUserID(context.Background(), 42), [8]byte{1})
	var body bin.Buffer
	if err := req.Encode(&body); err != nil {
		t.Fatal(err)
	}
	admitted, err := r.AdmitLayer(tlprofile.ProfileCanonical, &body, tlprofile.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	result, _, err := r.DispatchAdmitted(ctx, [8]byte{1}, 1, 0, 1, admitted)
	return result, err
}

func dispatchWalletCanonical(t *testing.T, r *Router, req bin.Object) (any, error) {
	t.Helper()
	result, err := dispatchWalletCanonicalRaw(t, r, req)
	if err != nil {
		return nil, err
	}
	var out bin.Buffer
	if err := result.Encode(&out); err != nil {
		t.Fatal(err)
	}
	decoded, err := tlprofile.DecodeObject(tlprofile.ProfileCanonical, &out, tlprofile.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	return dispatchCanonicalValue(decoded), nil
}

func newWalletLongtailRouter(t *testing.T) *Router {
	t.Helper()
	return New(Config{}, Deps{Wallet: &walletRPCFixture{
		links:   []domain.WalletLink{{UserID: 42, Address: "EQ-sender", PublicKey: make([]byte, 32)}},
		balance: 1000,
	}}, zaptest.NewLogger(t), clock.System)
}

func TestWalletTransactionsLookupResolvesRecorded(t *testing.T) {
	store := memory.NewWalletChainTransactionStore()
	if err := store.RecordWalletChainTransaction(context.Background(), domain.WalletChainTransaction{
		UserID: 42, RandomID: 77, MsgHash: "hash-77", PeerUserID: 7, PeerAddress: "EQ-peer",
		Comment: "hi", AmountNanoton: -1_000_000_000, Date: 1700000000,
	}); err != nil {
		t.Fatalf("record: %v", err)
	}
	r := New(Config{}, Deps{
		Wallet: &walletRPCFixture{
			links:   []domain.WalletLink{{UserID: 42, Address: "EQ-sender", PublicKey: make([]byte, 32)}},
			balance: 500,
		},
		ChainTransactions: store,
	}, zaptest.NewLogger(t), clock.System)

	out, err := dispatchWalletCanonical(t, r, &tg.WalletGetTransactionsByIDsRequest{ID: []string{"77"}})
	if err != nil {
		t.Fatalf("byIDs: %v", err)
	}
	txs, ok := out.(*tg.WalletTransactions)
	if !ok || len(txs.Transactions) != 1 || txs.Transactions[0].ID != "77" || txs.Transactions[0].Amount != -1_000_000_000 || txs.Balance != 500 {
		t.Fatalf("byIDs = %#v", out)
	}
	byHash, err := dispatchWalletCanonical(t, r, &tg.WalletGetTransactionsByMsgHashRequest{MsgHash: []string{"hash-77", "absent"}})
	if err != nil {
		t.Fatalf("byMsgHash: %v", err)
	}
	if txs, ok := byHash.(*tg.WalletTransactions); !ok || len(txs.Transactions) != 1 || txs.Transactions[0].ID != "77" {
		t.Fatalf("byMsgHash = %#v", byHash)
	}
}

// Every wallet.* / onramp method the client knows about must be handled, even
// when the answer is an empty result or a capability refusal, so polling does
// not produce an "Unhandled RPC (compatibility trace)" warning.
func TestWalletLongtailMethodsAreHandled(t *testing.T) {
	r := newWalletLongtailRouter(t)

	if out, err := dispatchWalletCanonical(t, r, &tg.WalletGetTransactionsByIDsRequest{ID: []string{"1", "2"}}); err != nil {
		t.Fatalf("getTransactionsByIDs: %v", err)
	} else if _, ok := out.(*tg.WalletTransactions); !ok {
		t.Fatalf("getTransactionsByIDs = %T", out)
	}
	if out, err := dispatchWalletCanonical(t, r, &tg.WalletGetTransactionsByMsgHashRequest{MsgHash: []string{"ab"}}); err != nil {
		t.Fatalf("getTransactionsByMsgHash: %v", err)
	} else if _, ok := out.(*tg.WalletTransactions); !ok {
		t.Fatalf("getTransactionsByMsgHash = %T", out)
	}
	if _, err := dispatchWalletCanonicalRaw(t, r, &tg.WalletGetBackupHolderDCsRequest{}); err != nil {
		t.Fatalf("getBackupHolderDCs: %v", err)
	}
	if out, err := dispatchWalletCanonical(t, r, &tg.WalletSetCardStickersRequest{}); err != nil {
		t.Fatalf("setCardStickers: %v", err)
	} else if _, ok := out.(*tg.WalletCard); !ok {
		t.Fatalf("setCardStickers = %T", out)
	}
	if out, err := dispatchWalletCanonical(t, r, &tg.PaymentsGetOnrampAvailabilityRequest{}); err != nil {
		t.Fatalf("onrampAvailability: %v", err)
	} else if _, ok := out.(*tg.OnrampAvailability); !ok {
		t.Fatalf("onrampAvailability = %T", out)
	}
	if _, err := dispatchWalletCanonicalRaw(t, r, &tg.PaymentsGetOnrampBaseCurrenciesRequest{}); err != nil {
		t.Fatalf("onrampBaseCurrencies: %v", err)
	}
}

func TestWalletLongtailUnavailableCapabilitiesRefuse(t *testing.T) {
	r := newWalletLongtailRouter(t)
	for name, req := range map[string]bin.Object{
		"enableBackup":             &tg.WalletEnableBackupRequest{},
		"disableBackup":            &tg.WalletDisableBackupRequest{},
		"exportSecretPhrase":       &tg.WalletExportSecretPhraseRequest{},
		"fetchEncryptedPhrasePart": &tg.WalletFetchEncryptedSecretPhrasePartRequest{},
		"onrampLimits":             &tg.PaymentsGetOnrampLimitsRequest{},
		"onrampQuote":              &tg.PaymentsGetOnrampQuoteRequest{},
	} {
		if _, err := dispatchWalletCanonical(t, r, req); err == nil {
			t.Fatalf("%s: expected a capability refusal, got none", name)
		}
	}
}
