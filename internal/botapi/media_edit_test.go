package botapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"telesrv/internal/domain"
)

type fakeEditGateway struct {
	*fakeBotAPIGateway

	mediaKind     string
	mediaCaption  string
	liveLat       float64
	liveLong      float64
	liveStopped   bool
	inlineCaption string
	inlineMarkup  bool
	msg           domain.Message
}

func (f *fakeEditGateway) BotAPIEditMessageMedia(_ context.Context, _ int64, _ int64, _ int, kind string, _ domain.BotAPIFileInput, caption string, _ []domain.MessageEntity, _ bool, _ *domain.MessageReplyMarkup) (domain.Message, error) {
	f.mediaKind, f.mediaCaption = kind, caption
	return f.msg, nil
}

func (f *fakeEditGateway) BotAPIEditMessageLiveLocation(_ context.Context, _ int64, _ int64, _ int, lat, long, _ float64, _ int, _ int, _ bool, _ *domain.MessageReplyMarkup) (domain.Message, error) {
	f.liveLat, f.liveLong = lat, long
	return f.msg, nil
}

func (f *fakeEditGateway) BotAPIStopMessageLiveLocation(_ context.Context, _ int64, _ int64, _ int, _ bool, _ *domain.MessageReplyMarkup) (domain.Message, error) {
	f.liveStopped = true
	return f.msg, nil
}

func (f *fakeEditGateway) BotAPIEditInlineMessageCaption(_ context.Context, _ int64, _ domain.BotInlineMessageID, caption string, _ []domain.MessageEntity, setMarkup bool, _ *domain.MessageReplyMarkup) (bool, error) {
	f.inlineCaption, f.inlineMarkup = caption, setMarkup
	return true, nil
}

func (f *fakeEditGateway) BotAPIEditInlineMessageReplyMarkup(_ context.Context, _ int64, _ domain.BotInlineMessageID, _ *domain.MessageReplyMarkup) (bool, error) {
	f.inlineMarkup = true
	return true, nil
}

func newEditHandler(gateway *fakeEditGateway) http.Handler {
	bots := &fakeBotAPIBots{profile: domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}}
	return (&handler{bots: bots, gateway: gateway}).routes()
}

func TestEditMessageMedia(t *testing.T) {
	gateway := &fakeEditGateway{fakeBotAPIGateway: &fakeBotAPIGateway{self: domain.User{ID: 1001, FirstName: "Bot"}}, msg: domain.Message{ID: 4, Peer: domain.Peer{Type: domain.PeerTypeUser, ID: 7}, Date: 1, Media: &domain.MessageMedia{Kind: domain.MessageMediaKindDocument, Document: &domain.Document{ID: 1}}}}
	h := newEditHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "editMessageMedia", `{"chat_id":7,"message_id":4,"media":{"type":"document","media":"https://example.com/f.pdf","caption":"doc"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if gateway.mediaKind != "document" || gateway.mediaCaption != "doc" {
		t.Fatalf("kind=%q caption=%q", gateway.mediaKind, gateway.mediaCaption)
	}
}

func TestEditMessageLiveLocation(t *testing.T) {
	gateway := &fakeEditGateway{fakeBotAPIGateway: &fakeBotAPIGateway{self: domain.User{ID: 1001, FirstName: "Bot"}}, msg: domain.Message{ID: 4, Peer: domain.Peer{Type: domain.PeerTypeUser, ID: 7}, Date: 1}}
	h := newEditHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "editMessageLiveLocation", `{"chat_id":7,"message_id":4,"latitude":12.5,"longitude":-3.25}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if gateway.liveLat != 12.5 || gateway.liveLong != -3.25 {
		t.Fatalf("lat=%v long=%v", gateway.liveLat, gateway.liveLong)
	}
}

func TestStopMessageLiveLocation(t *testing.T) {
	gateway := &fakeEditGateway{fakeBotAPIGateway: &fakeBotAPIGateway{self: domain.User{ID: 1001, FirstName: "Bot"}}, msg: domain.Message{ID: 4, Peer: domain.Peer{Type: domain.PeerTypeUser, ID: 7}, Date: 1}}
	h := newEditHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "stopMessageLiveLocation", `{"chat_id":7,"message_id":4}`)
	if rec.Code != http.StatusOK || !gateway.liveStopped {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestEditInlineMessageCaption(t *testing.T) {
	gateway := &fakeEditGateway{fakeBotAPIGateway: &fakeBotAPIGateway{self: domain.User{ID: 1001, FirstName: "Bot"}}}
	h := newEditHandler(gateway)
	id := domain.BotInlineMessageID{DCID: 2, OwnerID: 1001, ID: 9, AccessHash: 42}
	encoded, ok := encodeBotAPIInlineMessageID(id)
	if !ok {
		t.Fatal("encode inline id")
	}
	body, _ := json.Marshal(map[string]any{"inline_message_id": encoded, "caption": "inline cap"})
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "editMessageCaption", string(body))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if gateway.inlineCaption != "inline cap" {
		t.Fatalf("caption=%q", gateway.inlineCaption)
	}
	var resp apiResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	var result bool
	_ = json.Unmarshal(resp.Result, &result)
	if !result {
		t.Fatalf("inline edit must return true")
	}
}

func TestEditInlineMessageReplyMarkup(t *testing.T) {
	gateway := &fakeEditGateway{fakeBotAPIGateway: &fakeBotAPIGateway{self: domain.User{ID: 1001, FirstName: "Bot"}}}
	h := newEditHandler(gateway)
	id := domain.BotInlineMessageID{DCID: 2, OwnerID: 1001, ID: 9, AccessHash: 42}
	encoded, _ := encodeBotAPIInlineMessageID(id)
	body, _ := json.Marshal(map[string]any{"inline_message_id": encoded, "reply_markup": map[string]any{"inline_keyboard": []any{}}})
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "editMessageReplyMarkup", string(body))
	if rec.Code != http.StatusOK || !gateway.inlineMarkup {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}
