package wallet

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"telesrv/internal/testenv"
	"telesrv/internal/ton"
	"telesrv/internal/ton/offline"
)

// flakyChain fails the first Account read so the stream treats it as having no
// baseline and emits the next observed state.
type flakyChain struct {
	*offline.Chain
	calls     int
	failFirst bool
}

func (f *flakyChain) Account(ctx context.Context, address string) (ton.Account, error) {
	f.calls++
	if f.failFirst && f.calls == 1 {
		return ton.Account{}, errors.New("transient chain read")
	}
	return f.Chain.Account(ctx, address)
}

func TestWalletStreamAccountStateChange(t *testing.T) {
	testenv.RequiresPOSIX(t)
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "wallet")
	store, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	identity := NewService(store, &balanceProvider{}, "wallet.example")
	key := [8]byte{3}
	challenge, err := identity.GetProofChallenge(ctx, 55, key)
	if err != nil {
		t.Fatal(err)
	}
	public, sig := signChallenge(t, challenge, 5)
	if _, _, err := identity.ReplaceImported(ctx, 55, key, public, int(challenge.IssuedAt.Unix()), sig, false); err != nil {
		t.Fatalf("bind wallet: %v", err)
	}
	links, err := store.WalletLinks(ctx, []int64{55})
	if err != nil || len(links) != 1 {
		t.Fatalf("links = %+v err=%v", links, err)
	}
	base := offline.New(ton.NetworkMainnet)
	if err := base.Credit(links[0].Address, 5_000_000_000); err != nil {
		t.Fatal(err)
	}
	cipher := testCipher(t)
	chainSvc, err := NewChainService(&flakyChain{Chain: base, failFirst: true}, cipher, fakeKeyStore{}, ton.DefaultGasPolicy(), ton.NetworkMainnet)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(store, &balanceProvider{}, "wallet.example", WithChain(chainSvc))

	streamURL, expires, err := svc.IssueStreamURL(ctx, 55, "https://links.test/")
	if err != nil {
		t.Fatalf("IssueStreamURL: %v", err)
	}
	if expires <= int(time.Now().Unix()) {
		t.Fatalf("expires = %d is not in the future", expires)
	}
	parsed, err := url.Parse(streamURL)
	if err != nil || parsed.Path != "/wallet/stream" {
		t.Fatalf("stream URL = %q err=%v", streamURL, err)
	}
	token := parsed.Query().Get("token")
	if token == "" {
		t.Fatal("stream URL has no token")
	}

	h := NewStreamHandler(svc, "/wallet/stream")
	h.pollInterval = 20 * time.Millisecond
	h.keepAlive = 20 * time.Millisecond
	h.maxDuration = 120 * time.Millisecond
	req := httptest.NewRequest(http.MethodPost, "/wallet/stream?token="+token, strings.NewReader(`{"types":["account_state_change"]}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	body := rec.Body.String()
	if !strings.Contains(body, `{"status":"subscribed"}`) {
		t.Fatalf("stream did not send the subscribed ack: %q", body)
	}
	if !strings.Contains(body, `"account_state_change"`) || !strings.Contains(body, `"balance":"5000000000"`) {
		t.Fatalf("stream did not emit the account state change: %q", body)
	}

	// A bad token is rejected.
	bad := httptest.NewRecorder()
	h.ServeHTTP(bad, httptest.NewRequest(http.MethodGet, "/wallet/stream?token=nope", nil))
	if bad.Code != http.StatusUnauthorized {
		t.Fatalf("bad token status = %d, want 401", bad.Code)
	}
}
