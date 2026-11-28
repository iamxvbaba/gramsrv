package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"github.com/iamxvbaba/td/tlprofile"
	"go.uber.org/zap/zaptest"
)

// The Layer 234 onchain marketplace has no TON transaction backend: every method
// is input-validated and then fails closed with STARGIFT_ONCHAIN_UNAVAILABLE
// (a scoped 400), never the generic NOT_IMPLEMENTED trace.
func TestLayer234OnchainMethodsValidateThenFailClosed(t *testing.T) {
	r := New(Config{}, Deps{}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 7001)

	cases := []struct {
		name    string
		call    func() (any, error)
		wantErr string
	}{
		{
			name: "buy missing slug",
			call: func() (any, error) {
				return r.onPaymentsBuyStarGiftOnchain(ctx, &tg.PaymentsBuyStarGiftOnchainRequest{ExpectedAmount: 1})
			},
			wantErr: "STARGIFT_INVALID",
		},
		{
			name: "buy bad amount",
			call: func() (any, error) {
				return r.onPaymentsBuyStarGiftOnchain(ctx, &tg.PaymentsBuyStarGiftOnchainRequest{Slug: "gift", ExpectedAmount: 0})
			},
			wantErr: "STARS_AMOUNT_INVALID",
		},
		{
			name: "buy unavailable",
			call: func() (any, error) {
				return r.onPaymentsBuyStarGiftOnchain(ctx, &tg.PaymentsBuyStarGiftOnchainRequest{Slug: "gift", ExpectedAmount: 1})
			},
			wantErr: "STARGIFT_ONCHAIN_UNAVAILABLE",
		},
		{
			name: "update price bad amount",
			call: func() (any, error) {
				return r.onPaymentsUpdateStarGiftOnchainPrice(ctx, &tg.PaymentsUpdateStarGiftOnchainPriceRequest{Slug: "gift", Amount: 0})
			},
			wantErr: "STARS_AMOUNT_INVALID",
		},
		{
			name: "update price unavailable",
			call: func() (any, error) {
				return r.onPaymentsUpdateStarGiftOnchainPrice(ctx, &tg.PaymentsUpdateStarGiftOnchainPriceRequest{Slug: "gift", Amount: 10})
			},
			wantErr: "STARGIFT_ONCHAIN_UNAVAILABLE",
		},
		{
			name: "cancel sale unavailable",
			call: func() (any, error) {
				return r.onPaymentsCancelStarGiftOnchainSale(ctx, &tg.PaymentsCancelStarGiftOnchainSaleRequest{Slug: "gift"})
			},
			wantErr: "STARGIFT_ONCHAIN_UNAVAILABLE",
		},
		{
			name: "send offer bad duration",
			call: func() (any, error) {
				return r.onPaymentsSendStarGiftOnchainOffer(ctx, &tg.PaymentsSendStarGiftOnchainOfferRequest{Slug: "gift", Amount: 5, RandomID: 1})
			},
			wantErr: "INPUT_REQUEST_INVALID",
		},
		{
			name: "send offer unavailable",
			call: func() (any, error) {
				return r.onPaymentsSendStarGiftOnchainOffer(ctx, &tg.PaymentsSendStarGiftOnchainOfferRequest{Slug: "gift", Amount: 5, Duration: 60, RandomID: 1})
			},
			wantErr: "STARGIFT_ONCHAIN_UNAVAILABLE",
		},
		{
			name: "accept missing offer",
			call: func() (any, error) {
				return r.onPaymentsAcceptStarGiftOnchainOffer(ctx, &tg.PaymentsAcceptStarGiftOnchainOfferRequest{})
			},
			wantErr: "MESSAGE_ID_INVALID",
		},
		{
			name: "accept unavailable",
			call: func() (any, error) {
				return r.onPaymentsAcceptStarGiftOnchainOffer(ctx, &tg.PaymentsAcceptStarGiftOnchainOfferRequest{OfferMsgID: 3})
			},
			wantErr: "STARGIFT_ONCHAIN_UNAVAILABLE",
		},
		{
			name: "decline unavailable",
			call: func() (any, error) {
				return r.onPaymentsDeclineStarGiftOnchainOffer(ctx, &tg.PaymentsDeclineStarGiftOnchainOfferRequest{OfferMsgID: 3})
			},
			wantErr: "STARGIFT_ONCHAIN_UNAVAILABLE",
		},
		{
			name: "cancel offer unavailable",
			call: func() (any, error) {
				return r.onPaymentsCancelStarGiftOnchainOffer(ctx, &tg.PaymentsCancelStarGiftOnchainOfferRequest{OfferMsgID: 3})
			},
			wantErr: "STARGIFT_ONCHAIN_UNAVAILABLE",
		},
		{
			name: "withdraw unavailable",
			call: func() (any, error) {
				return r.onPaymentsWithdrawStarsRevenueToWallet(ctx, &tg.PaymentsWithdrawStarsRevenueToWalletRequest{Peer: &tg.InputPeerSelf{}})
			},
			wantErr: "STARS_REVENUE_WITHDRAWAL_UNAVAILABLE",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.call(); !tgerr.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %s", err, tc.wantErr)
			}
		})
	}
}

// The methods must authenticate before doing anything else.
func TestLayer234OnchainRequiresAuth(t *testing.T) {
	r := New(Config{}, Deps{}, zaptest.NewLogger(t), clock.System)
	ctx := context.Background()
	if _, err := r.onPaymentsBuyStarGiftOnchain(ctx, &tg.PaymentsBuyStarGiftOnchainRequest{Slug: "gift", ExpectedAmount: 1}); !tgerr.Is(err, "AUTH_KEY_UNREGISTERED") {
		t.Fatalf("unauthenticated buy err = %v, want AUTH_KEY_UNREGISTERED", err)
	}
	if _, err := r.onPaymentsWithdrawStarsRevenueToWallet(ctx, &tg.PaymentsWithdrawStarsRevenueToWalletRequest{Peer: &tg.InputPeerSelf{}}); !tgerr.Is(err, "AUTH_KEY_UNREGISTERED") {
		t.Fatalf("unauthenticated withdraw err = %v, want AUTH_KEY_UNREGISTERED", err)
	}
}

// The dispatch path (exact canonical admission) routes to the validated handler
// rather than the compatibility trace.
func TestLayer234OnchainDispatchesScopedError(t *testing.T) {
	r := New(Config{}, Deps{}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 7002)
	request := &tg.PaymentsBuyStarGiftOnchainRequest{Slug: "gift", ExpectedAmount: 1}
	body := encodeExactLayerRPC(t, tlprofile.ProfileCanonical, request)
	admitted, err := r.AdmitLayer(tlprofile.ProfileCanonical, &body, tlprofile.Limits{})
	if err != nil {
		t.Fatalf("admit canonical buyStarGiftOnchain: %v", err)
	}
	if _, _, err := r.DispatchAdmitted(ctx, [8]byte{}, 0, 0, 0, admitted); !tgerr.Is(err, "STARGIFT_ONCHAIN_UNAVAILABLE") {
		t.Fatalf("dispatch buyStarGiftOnchain err = %v, want STARGIFT_ONCHAIN_UNAVAILABLE", err)
	}
}
