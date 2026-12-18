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

type walletBackupFixture struct {
	*walletRPCFixture
	backup     domain.WalletBackup
	found      bool
	seenProofs map[walletProofKey]bool
}

func (f *walletBackupFixture) EnableBackup(_ context.Context, uid int64, parts [][]byte, newPublicKey []byte) (domain.WalletLink, int64, error) {
	f.backup = domain.WalletBackup{Enabled: true, Token: "tok-1", PublicKey: newPublicKey, Parts: parts}
	f.found = true
	return f.links[0], f.balance, nil
}
func (f *walletBackupFixture) DisableBackup(context.Context, int64) (domain.WalletLink, int64, error) {
	f.found = false
	return f.links[0], f.balance, nil
}
func (f *walletBackupFixture) Backup(context.Context, int64) (domain.WalletBackup, bool, error) {
	return f.backup, f.found, nil
}
func (f *walletBackupFixture) BackupDC() int { return 2 }

// VerifyOwnership enforces one-time proof consumption like the real
// app/wallet.Service; cryptographic verification lives in that service.
type walletProofKey struct {
	timestamp int
	signature string
}

func (f *walletBackupFixture) VerifyOwnership(_ context.Context, _ int64, _ [8]byte, timestamp int, signature []byte) error {
	key := walletProofKey{timestamp: timestamp, signature: string(signature)}
	if f.seenProofs == nil {
		f.seenProofs = map[walletProofKey]bool{}
	}
	if f.seenProofs[key] {
		return domain.ErrWalletProofInvalid
	}
	f.seenProofs[key] = true
	return nil
}

func TestWalletBackupFlow(t *testing.T) {
	f := &walletBackupFixture{walletRPCFixture: &walletRPCFixture{
		links:   []domain.WalletLink{{UserID: 42, Address: "EQ-sender", PublicKey: make([]byte, 32)}},
		balance: 1000,
	}}
	r := New(Config{}, Deps{Wallet: f}, zaptest.NewLogger(t), clock.System)

	enable := &tg.WalletEnableBackupRequest{
		Parts: [][]byte{[]byte("shard-1"), []byte("shard-2")},
		Proof: tg.WalletOwnershipProof{Timestamp: 101, Signature: []byte("proof-1")},
	}
	enable.SetNewPublicKey([]byte("pubkey"))
	out, err := dispatchWalletCanonical(t, r, enable)
	if err != nil {
		t.Fatalf("enableBackup: %v", err)
	}
	if state, ok := out.(*tg.WalletState); !ok || !state.BackupEnabled || !state.CanExportPhrase {
		t.Fatalf("enableBackup state = %#v", out)
	}

	exported, err := dispatchWalletCanonical(t, r, &tg.WalletExportSecretPhraseRequest{})
	if err != nil {
		t.Fatalf("exportSecretPhrase: %v", err)
	}
	parts, ok := exported.(*tg.WalletSecretPhraseParts)
	if !ok || parts.Token != "tok-1" || len(parts.DCs) != 1 || parts.DCs[0] != 2 {
		t.Fatalf("exportSecretPhrase = %#v", exported)
	}

	fetched, err := dispatchWalletCanonical(t, r, &tg.WalletFetchEncryptedSecretPhrasePartRequest{Token: "tok-1", PublicKey: []byte("pubkey")})
	if err != nil {
		t.Fatalf("fetchEncryptedSecretPhrasePart: %v", err)
	}
	if part, ok := fetched.(*tg.WalletEncryptedSecretPhrasePart); !ok || string(part.Data) != "shard-1shard-2" {
		t.Fatalf("fetch = %#v", fetched)
	}
	// A wrong token is refused.
	if _, err := dispatchWalletCanonical(t, r, &tg.WalletFetchEncryptedSecretPhrasePartRequest{Token: "wrong", PublicKey: []byte("pubkey")}); err == nil {
		t.Fatal("wrong token accepted")
	}

	if _, err := dispatchWalletCanonicalRaw(t, r, &tg.WalletGetBackupHolderDCsRequest{}); err != nil {
		t.Fatalf("getBackupHolderDcs: %v", err)
	}

	disabled, err := dispatchWalletCanonical(t, r, &tg.WalletDisableBackupRequest{
		Proof: tg.WalletOwnershipProof{Timestamp: 102, Signature: []byte("proof-2")},
	})
	if err != nil {
		t.Fatalf("disableBackup: %v", err)
	}
	if state, ok := disabled.(*tg.WalletState); !ok || state.BackupEnabled {
		t.Fatalf("disableBackup state = %#v", disabled)
	}
}

// A management proof is single-use: replaying the raw socket request must fail
// and the client must fetch a fresh challenge before the next action.
func TestWalletBackupRejectsReplayedOwnershipProof(t *testing.T) {
	f := &walletBackupFixture{walletRPCFixture: &walletRPCFixture{
		links:   []domain.WalletLink{{UserID: 42, Address: "EQ-sender", PublicKey: make([]byte, 32)}},
		balance: 1000,
	}}
	r := New(Config{}, Deps{Wallet: f}, zaptest.NewLogger(t), clock.System)

	proof := tg.WalletOwnershipProof{Timestamp: 201, Signature: []byte("one-shot")}
	enable := &tg.WalletEnableBackupRequest{Parts: [][]byte{[]byte("shard")}, Proof: proof}
	if _, err := dispatchWalletCanonical(t, r, enable); err != nil {
		t.Fatalf("first enableBackup: %v", err)
	}
	disable := &tg.WalletDisableBackupRequest{Proof: proof}
	if _, err := dispatchWalletCanonical(t, r, disable); err == nil {
		t.Fatal("replayed ownership proof was accepted for disableBackup")
	}
	// A new challenge produces a new proof and succeeds.
	disable.Proof = tg.WalletOwnershipProof{Timestamp: 202, Signature: []byte("fresh")}
	if _, err := dispatchWalletCanonical(t, r, disable); err != nil {
		t.Fatalf("disableBackup with fresh proof: %v", err)
	}
}

type walletStreamFixture struct {
	*walletRPCFixture
	baseURL string
	err     error
}

func (f *walletStreamFixture) IssueStreamURL(_ context.Context, _ int64, baseURL string) (string, int, error) {
	if f.err != nil {
		return "", 0, f.err
	}
	f.baseURL = baseURL
	return baseURL + "/wallet/stream?token=tok", 1700000000, nil
}

func TestWalletStreamingURL(t *testing.T) {
	f := &walletStreamFixture{walletRPCFixture: &walletRPCFixture{
		links: []domain.WalletLink{{UserID: 42, Address: "EQ-sender", PublicKey: make([]byte, 32)}},
	}}
	r := New(Config{PublicBaseURL: "https://links.test"}, Deps{Wallet: f}, zaptest.NewLogger(t), clock.System)
	out, err := dispatchWalletCanonical(t, r, &tg.ToncenterGetStreamingURLRequest{})
	if err != nil {
		t.Fatalf("getStreamingUrl: %v", err)
	}
	result, ok := out.(*tg.ToncenterStreamingURL)
	if !ok || result.URL != "https://links.test/wallet/stream?token=tok" || result.Expires != 1700000000 {
		t.Fatalf("getStreamingUrl = %#v", out)
	}

	// Without a public base URL the capability is unavailable.
	noBase := New(Config{}, Deps{Wallet: f}, zaptest.NewLogger(t), clock.System)
	if _, err := dispatchWalletCanonical(t, noBase, &tg.ToncenterGetStreamingURLRequest{}); err == nil {
		t.Fatal("streaming URL without a public base URL was accepted")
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
