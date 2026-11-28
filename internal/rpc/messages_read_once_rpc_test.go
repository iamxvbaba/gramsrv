package rpc

import (
	"context"
	"fmt"
	"testing"

	"github.com/iamxvbaba/td/bin"
	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap/zaptest"

	appdialogs "telesrv/internal/app/dialogs"
	appmessages "telesrv/internal/app/messages"
	appupdates "telesrv/internal/app/updates"
	appusers "telesrv/internal/app/users"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

func dialogForPeer(t *testing.T, store *memory.DialogStore, userID int64, peer domain.Peer) domain.Dialog {
	t.Helper()
	list, err := store.ListByUser(context.Background(), userID, domain.DialogFilter{Limit: 50})
	if err != nil {
		t.Fatalf("ListByUser(%d): %v", userID, err)
	}
	for _, dialog := range list.Dialogs {
		if dialog.Peer == peer {
			return dialog
		}
	}
	t.Fatalf("dialog %+v not found for user %d in %+v", peer, userID, list.Dialogs)
	return domain.Dialog{}
}

// Regression: a single messages.readHistory must clear the unread counter and
// deliver the sender's read receipt. Clearing only on the second read ("read
// twice to count it read") would leave the first read's response with an
// unchanged unread count and no outbox advance.
func TestMessagesReadHistoryOneReadClearsUnreadAndReceiptsSender(t *testing.T) {
	ctx := context.Background()
	users := memory.NewUserStore()
	alice, err := users.Create(ctx, domain.User{AccessHash: 11, Phone: "15550009601", FirstName: "Alice"})
	if err != nil {
		t.Fatalf("create alice: %v", err)
	}
	bob, err := users.Create(ctx, domain.User{AccessHash: 22, Phone: "15550009602", FirstName: "Bob"})
	if err != nil {
		t.Fatalf("create bob: %v", err)
	}
	dialogs := memory.NewDialogStore()
	messageStore := memory.NewMessageStore(dialogs)
	r := New(Config{}, Deps{
		Users:    appusers.NewService(users),
		Messages: appmessages.NewService(messageStore, dialogs),
		Dialogs:  appdialogs.NewService(dialogs),
		Updates:  appupdates.NewService(memory.NewUpdateStateStore(), memory.NewUpdateEventStore()),
	}, zaptest.NewLogger(t), clock.System)

	bobPeer := domain.Peer{Type: domain.PeerTypeUser, ID: bob.ID}
	alicePeer := domain.Peer{Type: domain.PeerTypeUser, ID: alice.ID}

	for i := 0; i < 2; i++ {
		if _, err := r.onMessagesSendMessage(WithUserID(ctx, alice.ID), &tg.MessagesSendMessageRequest{
			Peer:     &tg.InputPeerUser{UserID: bob.ID, AccessHash: bob.AccessHash},
			Message:  fmt.Sprintf("message %d", i),
			RandomID: 96001 + int64(i),
		}); err != nil {
			t.Fatalf("send message %d: %v", i, err)
		}
	}
	if got := dialogForPeer(t, dialogs, bob.ID, alicePeer).UnreadCount; got != 2 {
		t.Fatalf("bob unread after 2 sends = %d, want 2", got)
	}
	if got := dialogForPeer(t, dialogs, alice.ID, bobPeer).ReadOutboxMaxID; got != 0 {
		t.Fatalf("alice read_outbox after sends = %d, want 0", got)
	}

	// A single read to the top (max_id=0) from Bob.
	request := &tg.MessagesReadHistoryRequest{
		Peer:  &tg.InputPeerUser{UserID: alice.ID, AccessHash: alice.AccessHash},
		MaxID: 0,
	}
	var in bin.Buffer
	if err := request.Encode(&in); err != nil {
		t.Fatalf("encode readHistory: %v", err)
	}
	enc, err := r.Dispatch(WithUserID(ctx, bob.ID), [8]byte{1}, 0, &in)
	if err != nil {
		t.Fatalf("readHistory: %v", err)
	}
	affected, ok := enc.(*tg.MessagesAffectedMessages)
	if !ok {
		t.Fatalf("readHistory response = %T, want *tg.MessagesAffectedMessages", enc)
	}
	if affected.PtsCount == 0 {
		t.Fatalf("first read reported no change (pts=%d count=%d)", affected.Pts, affected.PtsCount)
	}

	readDialog := dialogForPeer(t, dialogs, bob.ID, alicePeer)
	if readDialog.UnreadCount != 0 {
		t.Fatalf("bob unread after ONE read = %d, want 0 (read-twice regression)", readDialog.UnreadCount)
	}
	if readDialog.ReadInboxMaxID != readDialog.TopMessage {
		t.Fatalf("bob read_inbox=%d top=%d, want the read to reach the top", readDialog.ReadInboxMaxID, readDialog.TopMessage)
	}
	if got := dialogForPeer(t, dialogs, alice.ID, bobPeer).ReadOutboxMaxID; got == 0 {
		t.Fatal("alice read receipt did not advance after Bob's single read")
	}

	// A second read is a no-op: the state already reflects a fully read chat.
	var repeat bin.Buffer
	if err := request.Encode(&repeat); err != nil {
		t.Fatalf("encode repeat readHistory: %v", err)
	}
	enc, err = r.Dispatch(WithUserID(ctx, bob.ID), [8]byte{1}, 0, &repeat)
	if err != nil {
		t.Fatalf("repeat readHistory: %v", err)
	}
	if repeatAffected, ok := enc.(*tg.MessagesAffectedMessages); !ok || repeatAffected.PtsCount != 0 {
		t.Fatalf("repeat read = %#v, want an unchanged response", enc)
	}
}
