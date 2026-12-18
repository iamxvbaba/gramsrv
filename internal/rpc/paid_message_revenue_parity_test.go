package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap/zaptest"

	appchannels "telesrv/internal/app/channels"
	appmessages "telesrv/internal/app/messages"
	appstars "telesrv/internal/app/stars"
	appusers "telesrv/internal/app/users"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

func TestMemoryPaidMessageRevenueMatchesRealSendFlows(t *testing.T) {
	ctx := context.Background()
	userStore := memory.NewUserStore()
	owner, err := userStore.Create(ctx, domain.User{AccessHash: 881, Phone: "15550008801", FirstName: "Owner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	sub, err := userStore.Create(ctx, domain.User{AccessHash: 882, Phone: "15550008802", FirstName: "Sub"})
	if err != nil {
		t.Fatalf("create sub: %v", err)
	}
	starsStore := memory.NewStarsStore()
	starsSvc := appstars.NewService(starsStore, appstars.WithStartingGrant(1000))
	channelStore := memory.NewChannelStore()
	channelsSvc := appchannels.NewService(channelStore)
	messageStore := memory.NewMessageStore()
	messagesSvc := appmessages.NewService(messageStore, memory.NewDialogStore())
	router := New(Config{}, Deps{
		Users:    appusers.NewService(userStore),
		Channels: channelsSvc,
		Messages: messagesSvc,
		Stars:    starsSvc,
	}, zaptest.NewLogger(t), clock.System)
	_ = router

	if _, err := starsSvc.GetBalance(ctx, sub.ID); err != nil {
		t.Fatalf("grant sub starting balance: %v", err)
	}
	// Private paid message: sender debited, recipient credited the 85% share on
	// the same Stars ledger that account.getPaidMessagesRevenue queries.
	sent, err := messagesSvc.SendPrivateText(ctx, sub.ID, domain.SendPrivateTextRequest{
		SenderUserID:    sub.ID,
		RecipientUserID: owner.ID,
		RandomID:        8801,
		Message:         "paid hello",
		Date:            1_700_008_800,
		PaidStars:       20,
	})
	if err != nil {
		t.Fatalf("send private paid message: %v", err)
	}
	if sent.PaidStars == nil || sent.PaidStars.Amount != 20 || sent.PaidStars.SenderBalance != 980 || sent.PaidStars.RecipientBalance != 17 {
		t.Fatalf("paid send result = %+v, want charge 20 with balances 980/17", sent.PaidStars)
	}
	if sent.SenderMessage.PaidStars != 20 || sent.RecipientMessage.PaidStars != 20 {
		t.Fatalf("message paid stars = %d/%d, want 20/20", sent.SenderMessage.PaidStars, sent.RecipientMessage.PaidStars)
	}
	privateRevenue, err := starsSvc.PaidMessagesRevenue(ctx, owner.ID, sub.ID)
	if err != nil || privateRevenue != 17 {
		t.Fatalf("private paid revenue = %d err=%v, want 17", privateRevenue, err)
	}

	// Paid monoforum message: the sender debit ledger row uses the parent
	// channel peer, so PaidMessagesChannelRevenue reports the credited share.
	created, err := channelsSvc.CreateChannel(ctx, owner.ID, domain.CreateChannelRequest{
		Title: "Paid DMs", Broadcast: true, Date: 1_700_008_800,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	enabled, err := channelStore.SetPaidMessagesPrice(ctx, owner.ID, created.Channel.ID, 10, true)
	if err != nil {
		t.Fatalf("enable paid messages: %v", err)
	}
	monoID := enabled.Channel.LinkedMonoforumID
	paid, err := channelStore.SendMonoforumMessage(ctx, domain.SendMonoforumMessageRequest{
		MonoforumID:    monoID,
		SenderUserID:   sub.ID,
		SavedPeer:      domain.Peer{Type: domain.PeerTypeUser, ID: sub.ID},
		RandomID:       8802,
		Message:        "paid dm",
		AllowPaidStars: 10,
		Date:           1_700_008_810,
	})
	if err != nil {
		t.Fatalf("send paid monoforum message: %v", err)
	}
	if paid.Message.PaidMessageStars != 10 || paid.SenderStarsBalance == nil || paid.SenderStarsBalance.Balance != 970 {
		t.Fatalf("paid monoforum result = %+v balance=%+v, want price 10 and balance 970", paid.Message, paid.SenderStarsBalance)
	}
	channelRevenue, err := starsSvc.PaidMessagesChannelRevenue(ctx, sub.ID, created.Channel.ID)
	if err != nil || channelRevenue != 8 {
		t.Fatalf("channel paid revenue = %d err=%v, want 8", channelRevenue, err)
	}
	// The same stores/ledger answer through the RPC surface too.
	parent := &tg.InputPeerChannel{ChannelID: created.Channel.ID, AccessHash: created.Channel.AccessHash}
	req := &tg.AccountGetPaidMessagesRevenueRequest{UserID: &tg.InputUser{UserID: sub.ID, AccessHash: sub.AccessHash}}
	req.SetParentPeer(parent)
	got, err := router.onAccountGetPaidMessagesRevenue(WithUserID(ctx, owner.ID), req)
	if err != nil || got.StarsAmount != 8 {
		t.Fatalf("RPC channel paid revenue = %+v err=%v, want 8", got, err)
	}
	directReq := &tg.AccountGetPaidMessagesRevenueRequest{UserID: &tg.InputUser{UserID: sub.ID, AccessHash: sub.AccessHash}}
	got, err = router.onAccountGetPaidMessagesRevenue(WithUserID(ctx, owner.ID), directReq)
	if err != nil || got.StarsAmount != 17 {
		t.Fatalf("RPC private paid revenue = %+v err=%v, want 17", got, err)
	}
}
