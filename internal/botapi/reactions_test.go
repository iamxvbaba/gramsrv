package botapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"telesrv/internal/domain"
)

type fakeReactionGateway struct {
	*fakeBotAPIGateway

	called     bool
	botID      int64
	chatID     int64
	messageID  int
	reactions  []domain.MessageReaction
	big        bool
	forcedErr  error
	resultTrue bool
}

func (f *fakeReactionGateway) BotAPISetMessageReaction(_ context.Context, botID, chatID int64, messageID int, reactions []domain.MessageReaction, big bool) error {
	f.called = true
	f.botID, f.chatID, f.messageID, f.big = botID, chatID, messageID, big
	f.reactions = append([]domain.MessageReaction(nil), reactions...)
	return f.forcedErr
}

func newReactionHandler(gateway GatewayService) http.Handler {
	bots := &fakeBotAPIBots{profile: domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}}
	return (&handler{bots: bots, gateway: gateway}).routes()
}

func TestSetMessageReactionEmoji(t *testing.T) {
	gateway := &fakeReactionGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}}
	h := newReactionHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "setMessageReaction",
		`{"chat_id":7,"message_id":4,"reaction":[{"type":"emoji","emoji":"👍"}],"is_big":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !gateway.called || gateway.botID != 1001 || gateway.chatID != 7 || gateway.messageID != 4 || !gateway.big {
		t.Fatalf("gateway call = %+v", gateway)
	}
	if len(gateway.reactions) != 1 || gateway.reactions[0].Type != domain.MessageReactionEmoji || gateway.reactions[0].Emoticon != "👍" {
		t.Fatalf("reactions = %+v", gateway.reactions)
	}
	var resp apiResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.OK {
		t.Fatalf("response = %+v", resp)
	}
}

func TestSetMessageReactionCustomEmojiAndClear(t *testing.T) {
	gateway := &fakeReactionGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}}
	h := newReactionHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "setMessageReaction",
		`{"chat_id":-1000000000001,"message_id":9,"reaction":[{"type":"custom_emoji","custom_emoji_id":"555"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if gateway.chatID != -1000000000001 || gateway.messageID != 9 || len(gateway.reactions) != 1 ||
		gateway.reactions[0].Type != domain.MessageReactionCustomEmoji || gateway.reactions[0].DocumentID != 555 {
		t.Fatalf("custom gateway call = %+v reactions=%+v", gateway, gateway.reactions)
	}

	gateway.called = false
	rec = performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "setMessageReaction",
		`{"chat_id":7,"message_id":4,"reaction":[]}`)
	if rec.Code != http.StatusOK || !gateway.called || len(gateway.reactions) != 0 {
		t.Fatalf("clear status=%d called=%v reactions=%+v body=%s", rec.Code, gateway.called, gateway.reactions, rec.Body.String())
	}
}

func TestSetMessageReactionRejectsInvalidInput(t *testing.T) {
	for _, body := range []string{
		`{"chat_id":7,"message_id":4,"reaction":[{"type":"emoji"}]}`,
		`{"chat_id":7,"message_id":4,"reaction":[{"type":"custom_emoji","custom_emoji_id":"x"}]}`,
		`{"chat_id":7,"message_id":4,"reaction":[{"type":"paid"}]}`,
		`{"chat_id":7,"message_id":4,"reaction":"not-json"}`,
		`{"chat_id":7,"message_id":0,"reaction":[{"type":"emoji","emoji":"👍"}]}`,
	} {
		gateway := &fakeReactionGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}}
		h := newReactionHandler(gateway)
		rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "setMessageReaction", body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body=%s status=%d want 400", body, rec.Code)
		}
		if gateway.called {
			t.Fatalf("body=%s reached gateway", body)
		}
	}
}

func TestSetMessageReactionGatewayErrorAndMissingGateway(t *testing.T) {
	gateway := &fakeReactionGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}, forcedErr: contextError("REACTION_INVALID")}
	h := newReactionHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "setMessageReaction",
		`{"chat_id":7,"message_id":4,"reaction":[{"type":"emoji","emoji":"👍"}]}`)
	if rec.Code != http.StatusBadRequest || !json.Valid(rec.Body.Bytes()) {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp apiResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Description != "REACTION_INVALID" {
		t.Fatalf("description=%q want REACTION_INVALID", resp.Description)
	}

	plain := newReactionHandler(&fakeBotAPIGateway{})
	rec = performBotAPIRequest(t, plain, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "setMessageReaction",
		`{"chat_id":7,"message_id":4,"reaction":[{"type":"emoji","emoji":"👍"}]}`)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("missing gateway status=%d body=%s", rec.Code, rec.Body.String())
	}
}

type contextError string

func (e contextError) Error() string { return string(e) }
