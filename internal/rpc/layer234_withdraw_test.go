package rpc

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"go.uber.org/zap/zaptest"

	"telesrv/internal/domain"
)

type withdrawTestAccount struct{ AccountService }

func (withdrawTestAccount) ConsumeTmpPassword(_ context.Context, _ int64, _ [8]byte, tmp []byte, _ time.Time) error {
	if len(tmp) == 0 {
		return domain.ErrTmpPasswordInvalid
	}
	return nil
}

func (withdrawTestAccount) RevenueWithdrawalPasswordState(context.Context, int64) (domain.RevenueWithdrawalPasswordState, error) {
	return domain.RevenueWithdrawalPasswordState{HasPassword: true, PasswordChangedAt: time.Now().Add(-48 * time.Hour)}, nil
}

type withdrawTestAuth struct{ AuthService }

func (withdrawTestAuth) Authorization(context.Context, [8]byte) (domain.Authorization, bool, error) {
	return domain.Authorization{AuthKeyID: [8]byte{1}, UserID: 7001, CreatedAt: time.Now().Add(-48 * time.Hour)}, true, nil
}

type withdrawTestChannels struct{ ChannelsService }

func (withdrawTestChannels) ResolveChannel(context.Context, int64, int64) (domain.ChannelView, error) {
	return domain.ChannelView{
		Self:    domain.ChannelMember{Role: domain.ChannelRoleCreator},
		Channel: domain.Channel{ID: 200, CreatorUserID: 7001},
	}, nil
}

type withdrawTestGifts struct {
	GiftsService
	got domain.ChannelRevenueWalletWithdrawalRequest
	res domain.ChannelRevenueWithdrawal
	err error
}

func (g *withdrawTestGifts) WithdrawChannelRevenueToWallet(_ context.Context, req domain.ChannelRevenueWalletWithdrawalRequest) (domain.ChannelRevenueWithdrawal, error) {
	g.got = req
	return g.res, g.err
}

func withdrawTestRouter(t *testing.T, gifts *withdrawTestGifts) *Router {
	t.Helper()
	return New(Config{}, Deps{
		Account:  withdrawTestAccount{},
		Auth:     withdrawTestAuth{},
		Channels: withdrawTestChannels{},
		Gifts:    gifts,
	}, zaptest.NewLogger(t), clock.System)
}

// payments.withdrawStarsRevenueToWallet debits the channel revenue and credits
// the creator through the wallet-direct store path, authenticated by a tmp
// password.
func TestLayer234WithdrawStarsRevenueToWallet(t *testing.T) {
	gifts := &withdrawTestGifts{}
	r := withdrawTestRouter(t, gifts)
	ctx := WithAuthKeyID(WithUserID(context.Background(), 7001), [8]byte{1})
	peer := &tg.InputPeerChannel{ChannelID: 200}

	req := &tg.PaymentsWithdrawStarsRevenueToWalletRequest{Peer: peer, TmpPassword: bytes.Repeat([]byte{7}, 32)}
	req.SetAmount(250)
	req.SetTon(true)
	result, err := r.onPaymentsWithdrawStarsRevenueToWallet(ctx, req)
	if err != nil {
		t.Fatalf("withdrawStarsRevenueToWallet: %v", err)
	}
	if ok, isBool := result.(bool); !isBool || !ok {
		t.Fatalf("result = %#v, want true", result)
	}
	if gifts.got.ChannelID != 200 || gifts.got.CreatorUserID != 7001 || gifts.got.Currency != domain.ChannelRevenueTON || gifts.got.Amount != 250 {
		t.Fatalf("withdraw request = %+v", gifts.got)
	}

	// Insufficient revenue maps to BALANCE_TOO_LOW.
	gifts.err = domain.ErrChannelRevenueInsufficient
	if _, err := r.onPaymentsWithdrawStarsRevenueToWallet(ctx, req); !tgerr.Is(err, "BALANCE_TOO_LOW") {
		t.Fatalf("insufficient err = %v, want BALANCE_TOO_LOW", err)
	}
	gifts.err = nil

	// A missing tmp password is refused before the ledger is touched.
	noProof := &tg.PaymentsWithdrawStarsRevenueToWalletRequest{Peer: peer}
	if _, err := r.onPaymentsWithdrawStarsRevenueToWallet(ctx, noProof); !tgerr.Is(err, "TMP_PASSWORD_INVALID") {
		t.Fatalf("missing tmp password err = %v, want TMP_PASSWORD_INVALID", err)
	}

	// Unauthenticated callers are refused.
	if _, err := r.onPaymentsWithdrawStarsRevenueToWallet(context.Background(), req); !tgerr.Is(err, "AUTH_KEY_UNREGISTERED") {
		t.Fatalf("unauthenticated err = %v, want AUTH_KEY_UNREGISTERED", err)
	}
}
