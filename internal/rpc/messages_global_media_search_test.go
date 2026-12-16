package rpc

import (
	"context"
	"strings"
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

func TestMessagesSearchGlobalMediaFilters(t *testing.T) {
	ctx := context.Background()
	userStore := memory.NewUserStore()
	alice, err := userStore.Create(ctx, domain.User{AccessHash: 41, Phone: "15550000041", FirstName: "Alice"})
	if err != nil {
		t.Fatalf("create alice: %v", err)
	}
	bob, err := userStore.Create(ctx, domain.User{AccessHash: 42, Phone: "15550000042", FirstName: "Bob"})
	if err != nil {
		t.Fatalf("create bob: %v", err)
	}
	dialogs := memory.NewDialogStore()
	messageStore := memory.NewMessageStore(dialogs)
	channelStore := memory.NewChannelStore()

	photo := func(id int64) *domain.MessageMedia {
		return &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto, Photo: &domain.Photo{ID: id, AccessHash: id}}
	}
	doc := func(attrs ...domain.DocumentAttribute) *domain.MessageMedia {
		return &domain.MessageMedia{Kind: domain.MessageMediaKindDocument, Document: &domain.Document{ID: 501, AccessHash: 501, Attributes: attrs}}
	}
	video := doc(domain.DocumentAttribute{Kind: domain.DocAttrVideo, W: 640, H: 360})
	file := doc(domain.DocumentAttribute{Kind: domain.DocAttrFilename, FileName: "file.bin"})
	voice := doc(domain.DocumentAttribute{Kind: domain.DocAttrAudio, Voice: true, AudioDuration: 3})
	urlEntity := []domain.MessageEntity{{Type: domain.MessageEntityURL, Offset: 13, Length: 14}}

	privateMessages := []struct {
		body  string
		media *domain.MessageMedia
		ents  []domain.MessageEntity
		date  int
	}{
		{"private photo needle", photo(11), nil, 1700001001},
		{"private video", video, nil, 1700001002},
		{"private file needle", file, nil, 1700001003},
		{"private voice", voice, nil, 1700001004},
		{"private link https://x.test", nil, urlEntity, 1700001005},
	}
	for i, item := range privateMessages {
		if _, err := messageStore.SendPrivateText(ctx, domain.SendPrivateTextRequest{
			SenderUserID: alice.ID, RecipientUserID: bob.ID, RandomID: int64(600 + i),
			Message: item.body, Media: item.media, Entities: item.ents, Date: item.date,
		}); err != nil {
			t.Fatalf("send private message %d: %v", i, err)
		}
	}

	created, err := channelStore.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: bob.ID, Title: "Global Media Group", Megagroup: true, Date: 1700000999,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelMessages := []struct {
		body  string
		media *domain.MessageMedia
		ents  []domain.MessageEntity
		date  int
	}{
		{"channel photo", photo(21), nil, 1700001011},
		{"channel video needle", video, nil, 1700001012},
		{"channel file", file, nil, 1700001013},
		{"channel voice", voice, nil, 1700001014},
		{"channel link https://y.test", nil, urlEntity, 1700001015},
	}
	for i, item := range channelMessages {
		if _, err := channelStore.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
			UserID: bob.ID, ChannelID: created.Channel.ID, RandomID: int64(700 + i),
			Message: item.body, Media: item.media, Entities: item.ents, Date: item.date,
		}); err != nil {
			t.Fatalf("send channel message %d: %v", i, err)
		}
	}

	r := New(Config{}, Deps{
		Users:    appusers.NewService(userStore),
		Messages: appmessages.NewService(messageStore, dialogs),
		Channels: appchannels.NewService(channelStore),
	}, zaptest.NewLogger(t), clock.System)
	reqCtx := WithUserID(ctx, bob.ID)

	search := func(filter tg.MessagesFilterClass, query string) []string {
		t.Helper()
		got, err := r.onMessagesSearchGlobal(reqCtx, &tg.MessagesSearchGlobalRequest{
			Q: query, Filter: filter, OffsetPeer: &tg.InputPeerEmpty{}, Limit: 20,
		})
		if err != nil {
			t.Fatalf("searchGlobal %T q=%q: %v", filter, query, err)
		}
		items := messagesFromMessagesClass(t, got)
		bodies := make([]string, 0, len(items))
		for _, item := range items {
			msg, ok := item.(*tg.Message)
			if !ok {
				t.Fatalf("global search item = %T, want *tg.Message", item)
			}
			bodies = append(bodies, msg.Message)
		}
		return bodies
	}
	wantBodies := func(name string, got []string, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: bodies = %v, want %v", name, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%s: bodies = %v, want %v", name, got, want)
			}
		}
	}

	wantBodies("photos", search(&tg.InputMessagesFilterPhotos{}, ""), "channel photo", "private photo needle")
	wantBodies("video", search(&tg.InputMessagesFilterVideo{}, ""), "channel video needle", "private video")
	wantBodies("photoVideo with query",
		search(&tg.InputMessagesFilterPhotoVideo{}, "needle"),
		"channel video needle", "private photo needle")
	wantBodies("document", search(&tg.InputMessagesFilterDocument{}, ""), "channel file", "private file needle")
	wantBodies("voice", search(&tg.InputMessagesFilterVoice{}, ""), "channel voice", "private voice")
	wantBodies("url", search(&tg.InputMessagesFilterURL{}, ""), "channel link https://y.test", "private link https://x.test")
	wantBodies("gif empty", search(&tg.InputMessagesFilterGif{}, ""))

	if got, err := r.onMessagesSearchGlobal(reqCtx, &tg.MessagesSearchGlobalRequest{
		Filter: &tg.InputMessagesFilterChatPhotos{}, OffsetPeer: &tg.InputPeerEmpty{}, Limit: 20,
	}); err != nil {
		t.Fatalf("chat photos global search: %v", err)
	} else if items := messagesFromMessagesClass(t, got); len(items) != 0 {
		t.Fatalf("chat photos global search returned %d messages, want 0", len(items))
	}
	if _, err := r.onMessagesSearchGlobal(reqCtx, &tg.MessagesSearchGlobalRequest{
		Filter: &tg.InputMessagesFilterEmpty{}, OffsetPeer: &tg.InputPeerEmpty{}, Limit: 20,
	}); err == nil || !strings.Contains(err.Error(), "SEARCH_QUERY_EMPTY") {
		t.Fatalf("empty non-media global search err = %v, want SEARCH_QUERY_EMPTY", err)
	}
}
