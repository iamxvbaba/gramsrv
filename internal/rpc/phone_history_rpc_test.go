package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap/zaptest"

	appmessages "telesrv/internal/app/messages"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

func TestMessagesDeletePhoneCallHistory(t *testing.T) {
	ctx := context.Background()
	userStore := memory.NewUserStore()
	alice, err := userStore.Create(ctx, domain.User{AccessHash: 51, Phone: "15550000051", FirstName: "Alice"})
	if err != nil {
		t.Fatalf("create alice: %v", err)
	}
	bob, err := userStore.Create(ctx, domain.User{AccessHash: 52, Phone: "15550000052", FirstName: "Bob"})
	if err != nil {
		t.Fatalf("create bob: %v", err)
	}
	dialogs := memory.NewDialogStore()
	messageStore := memory.NewMessageStore(dialogs)
	r := New(Config{}, Deps{Messages: appmessages.NewService(messageStore, dialogs)}, zaptest.NewLogger(t), clock.System)

	callMedia := func(id int64, reason domain.PhoneCallDiscardReason, duration int) *domain.MessageMedia {
		return &domain.MessageMedia{
			Kind: domain.MessageMediaKindService,
			ServiceAction: &domain.MessageServiceAction{
				Kind: domain.MessageServiceActionPhoneCall,
				Call: &domain.MessagePhoneCallAction{CallID: id, Reason: string(reason), Duration: duration},
			},
		}
	}
	send := func(sender, recipient, randomID int64, body string, media *domain.MessageMedia, date int) {
		t.Helper()
		if _, err := messageStore.SendPrivateText(ctx, domain.SendPrivateTextRequest{
			SenderUserID: sender, RecipientUserID: recipient, RandomID: randomID,
			Message: body, Media: media, Date: date,
		}); err != nil {
			t.Fatalf("send %d: %v", randomID, err)
		}
	}
	send(alice.ID, bob.ID, 801, "hello", nil, 1700002001)
	send(alice.ID, bob.ID, 802, "", callMedia(1, domain.PhoneCallDiscardReasonMissed, 0), 1700002002)
	send(bob.ID, alice.ID, 803, "", callMedia(2, domain.PhoneCallDiscardReasonHangup, 30), 1700002003)

	phoneCalls := func(ownerID int64, missedOnly bool) domain.MessageList {
		t.Helper()
		list, err := messageStore.ListByUser(ctx, ownerID, domain.MessageFilter{
			PhoneCallsOnly: true, MissedPhoneCallsOnly: missedOnly, Limit: 20,
		})
		if err != nil {
			t.Fatalf("list phone calls for %d: %v", ownerID, err)
		}
		return list
	}
	if got := phoneCalls(bob.ID, false); len(got.Messages) != 2 {
		t.Fatalf("bob phone calls = %d, want 2", len(got.Messages))
	}
	if got := phoneCalls(bob.ID, true); len(got.Messages) != 1 || got.Messages[0].Media.ServiceAction.Call.CallID != 1 {
		t.Fatalf("bob missed calls = %+v, want only call 1", got.Messages)
	}

	bobCtx := WithUserID(ctx, bob.ID)
	first, err := r.onMessagesDeletePhoneCallHistory(bobCtx, &tg.MessagesDeletePhoneCallHistoryRequest{})
	if err != nil {
		t.Fatalf("delete phone call history: %v", err)
	}
	if len(first.Messages) != 2 || first.Pts == 0 || first.Offset != 0 {
		t.Fatalf("first delete result = %+v, want 2 messages, pts>0, offset=0", first)
	}
	if got := phoneCalls(bob.ID, false); len(got.Messages) != 0 {
		t.Fatalf("bob phone calls after delete = %d, want 0", len(got.Messages))
	}
	remaining, err := messageStore.ListByUser(ctx, bob.ID, domain.MessageFilter{Limit: 20})
	if err != nil || len(remaining.Messages) != 1 || remaining.Messages[0].Body != "hello" {
		t.Fatalf("bob remaining messages = %+v err=%v, want only normal text", remaining.Messages, err)
	}
	if got := phoneCalls(alice.ID, false); len(got.Messages) != 2 {
		t.Fatalf("alice phone calls after non-revoke delete = %d, want 2", len(got.Messages))
	}

	send(alice.ID, bob.ID, 804, "", callMedia(3, domain.PhoneCallDiscardReasonBusy, 0), 1700002004)
	if got := phoneCalls(alice.ID, false); len(got.Messages) != 3 {
		t.Fatalf("alice phone calls after third call = %d, want 3", len(got.Messages))
	}
	revoke := &tg.MessagesDeletePhoneCallHistoryRequest{}
	revoke.SetRevoke(true)
	second, err := r.onMessagesDeletePhoneCallHistory(bobCtx, revoke)
	if err != nil {
		t.Fatalf("delete phone call history with revoke: %v", err)
	}
	if len(second.Messages) != 1 || second.Pts == 0 {
		t.Fatalf("revoke delete result = %+v, want 1 message and pts>0", second)
	}
	if got := phoneCalls(bob.ID, false); len(got.Messages) != 0 {
		t.Fatalf("bob phone calls after revoke = %d, want 0", len(got.Messages))
	}
	if got := phoneCalls(alice.ID, false); len(got.Messages) != 2 {
		t.Fatalf("alice phone calls after revoke = %d, want 2 remaining", len(got.Messages))
	}

	empty, err := r.onMessagesDeletePhoneCallHistory(bobCtx, &tg.MessagesDeletePhoneCallHistoryRequest{})
	if err != nil || len(empty.Messages) != 0 || empty.Offset != 0 {
		t.Fatalf("empty delete result = %+v err=%v, want no messages", empty, err)
	}
}
