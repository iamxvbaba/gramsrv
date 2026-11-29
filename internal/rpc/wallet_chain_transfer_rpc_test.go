package rpc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap/zaptest"

	walletapp "telesrv/internal/app/wallet"
	"telesrv/internal/domain"
	"telesrv/internal/ton"
)

// walletChainAccount is a minimal account service: the on-chain path only needs
// the tmp-password check.
type walletChainAccount struct {
	AccountService
	err error
}

func (a walletChainAccount) CheckTmpPassword(context.Context, int64, [8]byte, []byte, time.Time) error {
	return a.err
}

func (a walletChainAccount) ConsumeTmpPassword(context.Context, int64, [8]byte, []byte, time.Time) error {
	return a.err
}

// walletChainFixture is a wallet that advertises a real chain and records the
// transfer it is asked to submit, while still carrying the ledger fixture so the
// disabled path stays exercisable.
type walletChainFixture struct {
	*walletTransferServiceFixture
	enabled    bool
	chainCalls int
	got        walletapp.ChainTransferRequest
	err        error
}

func (f *walletChainFixture) OnChainEnabled() bool { return f.enabled }

func (f *walletChainFixture) TransferOnChain(_ context.Context, req walletapp.ChainTransferRequest) (walletapp.ChainTransferResult, error) {
	f.chainCalls++
	f.got = req
	if f.err != nil {
		return walletapp.ChainTransferResult{}, f.err
	}
	return walletapp.ChainTransferResult{Seqno: 9, SenderAddress: "EQ-sender"}, nil
}

func newWalletChainRouter(t *testing.T, f *walletChainFixture, err error) *Router {
	t.Helper()
	return New(Config{}, Deps{
		Wallet:  f,
		Users:   walletTransferUsers{},
		Account: walletChainAccount{err: err},
	}, zaptest.NewLogger(t), clock.System)
}

// consumingChainAccount models the one-use tmp password: the first consume
// succeeds, every later consume of the same authorization fails.
type consumingChainAccount struct {
	AccountService
	consumed map[[8]byte]bool
}

func (a *consumingChainAccount) ConsumeTmpPassword(_ context.Context, _ int64, key [8]byte, _ []byte, _ time.Time) error {
	if a.consumed == nil {
		a.consumed = map[[8]byte]bool{}
	}
	if a.consumed[key] {
		return domain.ErrTmpPasswordInvalid
	}
	a.consumed[key] = true
	return nil
}

// A repeated on-chain send with the same tmp password must not sign a second
// transfer: the grant is consumed by the first attempt.
func TestWalletSendTransferOnChainIsNotReplayable(t *testing.T) {
	gifts := &walletTransferGifts{}
	f := &walletChainFixture{
		walletTransferServiceFixture: &walletTransferServiceFixture{
			walletRPCFixture:    &walletRPCFixture{links: []domain.WalletLink{{UserID: 42, Address: "EQ-sender", PublicKey: make([]byte, 32)}}},
			walletTransferGifts: gifts,
		},
		enabled: true,
	}
	r := New(Config{}, Deps{Wallet: f, Users: walletTransferUsers{}, Account: &consumingChainAccount{}}, zaptest.NewLogger(t), clock.System)
	request := func() *tg.WalletSendTransferRequest {
		return &tg.WalletSendTransferRequest{
			UserID: &tg.InputUser{UserID: 7}, RandomID: 99, DataNormal: chainTransferBody(t, 7, 99, 1_000_000_000),
		}
	}
	if _, err := dispatchWallet230Err(t, r, request()); err != nil {
		t.Fatalf("first on-chain send: %v", err)
	}
	_, err := dispatchWallet230Err(t, r, request())
	if err == nil || !strings.Contains(err.Error(), "TMP_PASSWORD_INVALID") {
		t.Fatalf("replay err = %v, want TMP_PASSWORD_INVALID", err)
	}
	if f.chainCalls != 1 {
		t.Fatalf("chain calls = %d, want 1 (no second signature)", f.chainCalls)
	}
}

func chainTransferBody(t *testing.T, recipient int64, randomID, amount int64) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"version": 1, "recipient_user_id": recipient, "random_id": randomID,
		"amount_nanoton": amount, "comment": "on chain",
		"tmp_password": base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestWalletSendTransferUsesChainWhenEnabled(t *testing.T) {
	gifts := &walletTransferGifts{}
	f := &walletChainFixture{
		walletTransferServiceFixture: &walletTransferServiceFixture{
			walletRPCFixture:    &walletRPCFixture{links: []domain.WalletLink{{UserID: 42, Address: "EQ-sender", PublicKey: make([]byte, 32)}}},
			walletTransferGifts: gifts,
		},
		enabled: true,
	}
	r := newWalletChainRouter(t, f, nil)
	out := dispatchWallet230(t, r, &tg.WalletSendTransferRequest{
		UserID: &tg.InputUser{UserID: 7}, RandomID: 99, DataNormal: chainTransferBody(t, 7, 99, 1_000_000_000),
	})
	if out == nil {
		t.Fatal("on-chain transfer returned nothing")
	}
	if f.chainCalls != 1 {
		t.Fatalf("chain calls = %d, want 1", f.chainCalls)
	}
	if gifts.calls != 0 {
		t.Fatalf("ledger calls = %d, want 0 on the chain path", gifts.calls)
	}
	if f.got.FromUserID != 42 || f.got.AmountNanoton != 1_000_000_000 || f.got.RandomID != 99 || f.got.Comment != "on chain" {
		t.Fatalf("unexpected chain request %+v", f.got)
	}
	if f.got.ToAddress == "" {
		t.Fatal("recipient address was not forwarded")
	}
}

func TestWalletSendTransferFallsBackToLedgerWhenChainDisabled(t *testing.T) {
	gifts := &walletTransferGifts{}
	f := &walletChainFixture{
		walletTransferServiceFixture: &walletTransferServiceFixture{
			walletRPCFixture:    &walletRPCFixture{links: []domain.WalletLink{{UserID: 42, Address: "EQ-sender", PublicKey: make([]byte, 32)}}},
			walletTransferGifts: gifts,
		},
		enabled: false,
	}
	r := newWalletChainRouter(t, f, nil)
	if _, err := dispatchWallet230Err(t, r, &tg.WalletSendTransferRequest{
		UserID: &tg.InputUser{UserID: 7}, RandomID: 99, DataNormal: chainTransferBody(t, 7, 99, 1_000_000_000),
	}); err != nil {
		t.Fatalf("ledger fallback failed: %v", err)
	}
	if f.chainCalls != 0 {
		t.Fatalf("chain calls = %d, want 0 when disabled", f.chainCalls)
	}
	if gifts.calls != 1 {
		t.Fatalf("ledger calls = %d, want 1", gifts.calls)
	}
}

func TestWalletSendTransferOnChainAuthorizationAndErrors(t *testing.T) {
	tests := []struct {
		name     string
		authErr  error
		chainErr error
		want     string
	}{
		{name: "bad tmp password", authErr: domain.ErrTmpPasswordInvalid, want: "TMP_PASSWORD_INVALID"},
		{name: "insufficient", chainErr: walletapp.ErrChainInsufficient, want: "BALANCE_TOO_LOW"},
		{name: "imported wallet", chainErr: walletapp.ErrChainKeyMissing, want: "WALLET_TRANSFER_DISABLED"},
		{name: "unavailable", chainErr: ton.ErrUnavailable, want: "WALLET_PROVIDER_UNAVAILABLE"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gifts := &walletTransferGifts{}
			f := &walletChainFixture{
				walletTransferServiceFixture: &walletTransferServiceFixture{
					walletRPCFixture:    &walletRPCFixture{links: []domain.WalletLink{{UserID: 42, Address: "EQ-sender", PublicKey: make([]byte, 32)}}},
					walletTransferGifts: gifts,
				},
				enabled: true,
				err:     tc.chainErr,
			}
			r := newWalletChainRouter(t, f, tc.authErr)
			_, err := dispatchWallet230Err(t, r, &tg.WalletSendTransferRequest{
				UserID: &tg.InputUser{UserID: 7}, RandomID: 99, DataNormal: chainTransferBody(t, 7, 99, 1_000_000_000),
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if tc.authErr == nil && f.chainCalls != 1 {
				t.Fatalf("chain calls = %d, want 1", f.chainCalls)
			}
		})
	}
}
