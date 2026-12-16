package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap/zaptest"

	appchannels "telesrv/internal/app/channels"
	appmessages "telesrv/internal/app/messages"
	appusers "telesrv/internal/app/users"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

func newSentMediaRPCTestFixture(t *testing.T) (*Router, *memory.UserStore, *memory.MessageStore, *memory.ChannelStore, domain.User, domain.User, int64) {
	t.Helper()
	ctx := context.Background()
	users := memory.NewUserStore()
	owner, err := users.Create(ctx, domain.User{AccessHash: 9601, Phone: "1555096001", FirstName: "Owner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	friend, err := users.Create(ctx, domain.User{AccessHash: 9602, Phone: "1555096002", FirstName: "Friend"})
	if err != nil {
		t.Fatalf("create friend: %v", err)
	}
	dialogs := memory.NewDialogStore()
	messages := memory.NewMessageStore(dialogs)
	channels := memory.NewChannelStore()
	r := New(Config{DC: 2, IP: "127.0.0.1", Port: 2398}, Deps{
		Users:    appusers.NewService(users),
		Messages: appmessages.NewService(messages, dialogs),
		Channels: appchannels.NewService(channels),
	}, zaptest.NewLogger(t), clock.System)
	photo := func(id int64) *domain.MessageMedia {
		return &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto, Photo: &domain.Photo{ID: id, AccessHash: id + 1, DCID: 2}}
	}
	if _, err := messages.SendPrivateText(ctx, domain.SendPrivateTextRequest{
		SenderUserID: owner.ID, RecipientUserID: friend.ID, RandomID: 1, Message: "owner private photo",
		Media: photo(101), Date: 1700000100,
	}); err != nil {
		t.Fatalf("send owner private photo: %v", err)
	}
	if _, err := messages.SendPrivateText(ctx, domain.SendPrivateTextRequest{
		SenderUserID: friend.ID, RecipientUserID: owner.ID, RandomID: 2, Message: "friend private photo",
		Media: photo(102), Date: 1700000101,
	}); err != nil {
		t.Fatalf("send friend private photo: %v", err)
	}
	if _, err := messages.SendPrivateText(ctx, domain.SendPrivateTextRequest{
		SenderUserID: owner.ID, RecipientUserID: friend.ID, RandomID: 3, Message: "owner private text", Date: 1700000102,
	}); err != nil {
		t.Fatalf("send owner private text: %v", err)
	}
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "Personal SentMedia", Megagroup: true,
		MemberUserIDs: []int64{friend.ID}, Date: 1700000090,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	if _, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner.ID, ChannelID: created.Channel.ID, RandomID: 11, Message: "owner channel photo",
		Media: photo(103), Date: 1700000103,
	}); err != nil {
		t.Fatalf("send owner channel photo: %v", err)
	}
	if _, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner.ID, ChannelID: created.Channel.ID, RandomID: 12, Message: "owner channel doc",
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindDocument, Document: &domain.Document{
			ID: 104, AccessHash: 105, Attributes: []domain.DocumentAttribute{{Kind: domain.DocAttrFilename, FileName: "a.pdf"}},
		}}, Date: 1700000104,
	}); err != nil {
		t.Fatalf("send owner channel doc: %v", err)
	}
	if _, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: friend.ID, ChannelID: created.Channel.ID, RandomID: 13, Message: "friend channel photo",
		Media: photo(106), Date: 1700000105,
	}); err != nil {
		t.Fatalf("send friend channel photo: %v", err)
	}
	if _, err := users.UpdatePersonalChannel(ctx, owner.ID, created.Channel.ID); err != nil {
		t.Fatalf("set personal channel: %v", err)
	}
	return r, users, messages, channels, owner, friend, created.Channel.ID
}

func TestMessagesSearchSentMediaFiltersByAuthorAndCategory(t *testing.T) {
	ctx := context.Background()
	r, _, _, _, owner, friend, _ := newSentMediaRPCTestFixture(t)

	got, err := r.onMessagesSearchSentMedia(WithUserID(ctx, owner.ID), &tg.MessagesSearchSentMediaRequest{
		Filter: &tg.InputMessagesFilterPhotos{}, Limit: 50,
	})
	if err != nil {
		t.Fatalf("search sent photos: %v", err)
	}
	list, ok := got.(*tg.MessagesMessages)
	if !ok {
		t.Fatalf("result = %T, want *tg.MessagesMessages", got)
	}
	bodies := make(map[string]bool)
	for _, item := range list.Messages {
		msg, ok := item.(*tg.Message)
		if !ok {
			t.Fatalf("message = %T", item)
		}
		bodies[msg.Message] = true
	}
	if len(list.Messages) != 2 || !bodies["owner private photo"] || !bodies["owner channel photo"] {
		t.Fatalf("owner sent photos = %v, want owner private+channel only", bodies)
	}
	if bodies["friend private photo"] || bodies["friend channel photo"] {
		t.Fatalf("search leaked another author's media: %v", bodies)
	}

	docs, err := r.onMessagesSearchSentMedia(WithUserID(ctx, owner.ID), &tg.MessagesSearchSentMediaRequest{
		Filter: &tg.InputMessagesFilterDocument{}, Limit: 50,
	})
	if err != nil {
		t.Fatalf("search sent docs: %v", err)
	}
	if got, ok := docs.(*tg.MessagesMessages); !ok || len(got.Messages) != 1 || got.Messages[0].(*tg.Message).Message != "owner channel doc" {
		t.Fatalf("owner sent docs = %#v", docs)
	}

	filtered, err := r.onMessagesSearchSentMedia(WithUserID(ctx, owner.ID), &tg.MessagesSearchSentMediaRequest{
		Q: "CHANNEL", Filter: &tg.InputMessagesFilterPhotos{}, Limit: 50,
	})
	if err != nil {
		t.Fatalf("search sent photos with query: %v", err)
	}
	if got, ok := filtered.(*tg.MessagesMessages); !ok || len(got.Messages) != 1 || got.Messages[0].(*tg.Message).Message != "owner channel photo" {
		t.Fatalf("filtered sent photos = %#v", filtered)
	}

	// Another user only sees their own sent photo.
	other, err := r.onMessagesSearchSentMedia(WithUserID(ctx, friend.ID), &tg.MessagesSearchSentMediaRequest{
		Filter: &tg.InputMessagesFilterPhotos{}, Limit: 50,
	})
	if err != nil {
		t.Fatalf("search friend sent photos: %v", err)
	}
	if got, ok := other.(*tg.MessagesMessages); !ok || len(got.Messages) != 2 {
		t.Fatalf("friend sent photos = %#v, want two", other)
	}
	// Non-media/pseudo filters fail closed to empty.
	empty, err := r.onMessagesSearchSentMedia(WithUserID(ctx, owner.ID), &tg.MessagesSearchSentMediaRequest{
		Filter: &tg.InputMessagesFilterChatPhotos{}, Limit: 50,
	})
	if err != nil {
		t.Fatalf("search sent chat photos: %v", err)
	}
	if got, ok := empty.(*tg.MessagesMessages); !ok || len(got.Messages) != 0 {
		t.Fatalf("chat photos result = %#v, want empty", empty)
	}
}

func TestMessagesGetPersonalChannelHistoryRespectsVisibility(t *testing.T) {
	ctx := context.Background()
	r, users, _, _, owner, friend, _ := newSentMediaRPCTestFixture(t)
	stranger, err := users.Create(ctx, domain.User{AccessHash: 9603, Phone: "1555096003", FirstName: "Stranger"})
	if err != nil {
		t.Fatalf("create stranger: %v", err)
	}
	got, err := r.onMessagesGetPersonalChannelHistory(WithUserID(ctx, owner.ID), &tg.MessagesGetPersonalChannelHistoryRequest{
		UserID: &tg.InputUser{UserID: owner.ID, AccessHash: owner.AccessHash}, Limit: 20,
	})
	if err != nil {
		t.Fatalf("owner personal channel history: %v", err)
	}
	history, ok := got.(*tg.MessagesChannelMessages)
	if !ok {
		t.Fatalf("owner history = %T, want *tg.MessagesChannelMessages", got)
	}
	seenBodies := map[string]bool{}
	for _, item := range history.Messages {
		if msg, ok := item.(*tg.Message); ok {
			seenBodies[msg.Message] = true
		}
	}
	if !seenBodies["owner channel photo"] || !seenBodies["owner channel doc"] || !seenBodies["friend channel photo"] {
		t.Fatalf("owner personal channel messages = %d bodies=%v, want channel posts", len(history.Messages), seenBodies)
	}
	if history.Chats == nil || len(history.Chats) == 0 {
		t.Fatal("personal channel history missing channel chat")
	}
	// A member can read the personal channel too.
	memberGot, err := r.onMessagesGetPersonalChannelHistory(WithUserID(ctx, friend.ID), &tg.MessagesGetPersonalChannelHistoryRequest{
		UserID: &tg.InputUser{UserID: owner.ID, AccessHash: owner.AccessHash}, Limit: 20,
	})
	if err != nil {
		t.Fatalf("member personal channel history: %v", err)
	}
	if got, ok := memberGot.(*tg.MessagesChannelMessages); !ok || len(got.Messages) < 3 {
		t.Fatalf("member personal channel history = %#v, want at least 3 messages", memberGot)
	}
	// A non-member cannot resolve the private personal channel: empty, not an error.
	empty, err := r.onMessagesGetPersonalChannelHistory(WithUserID(ctx, stranger.ID), &tg.MessagesGetPersonalChannelHistoryRequest{
		UserID: &tg.InputUser{UserID: owner.ID, AccessHash: owner.AccessHash}, Limit: 20,
	})
	if err != nil {
		t.Fatalf("non-member personal channel history: %v", err)
	}
	if got, ok := empty.(*tg.MessagesMessages); !ok || len(got.Messages) != 0 {
		t.Fatalf("non-member personal channel history = %#v, want empty", empty)
	}
	// No personal channel configured returns empty.
	if _, err := users.UpdatePersonalChannel(ctx, owner.ID, 0); err != nil {
		t.Fatalf("clear personal channel: %v", err)
	}
	empty, err = r.onMessagesGetPersonalChannelHistory(WithUserID(ctx, owner.ID), &tg.MessagesGetPersonalChannelHistoryRequest{
		UserID: &tg.InputUser{UserID: owner.ID, AccessHash: owner.AccessHash}, Limit: 20,
	})
	if err != nil {
		t.Fatalf("cleared personal channel history: %v", err)
	}
	if got, ok := empty.(*tg.MessagesMessages); !ok || len(got.Messages) != 0 {
		t.Fatalf("cleared personal channel history = %#v, want empty", empty)
	}
}
