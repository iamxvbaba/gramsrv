package botapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"telesrv/internal/domain"
)

type fakeForwardGateway struct {
	*fakeBotAPIGateway

	messages    []domain.Message
	forwardIDs  []int
	fromChatID  int64
	toChatID    int64
	copyCaption string
	copyHasCap  bool
	protect     bool
	callErr     error
}

func (f *fakeForwardGateway) BotAPIForwardMessages(_ context.Context, _ int64, toChatID, fromChatID int64, messageIDs []int, _, protect bool, _ int, _ int) ([]domain.Message, error) {
	f.toChatID, f.fromChatID, f.forwardIDs, f.protect = toChatID, fromChatID, messageIDs, protect
	if f.callErr != nil {
		return nil, f.callErr
	}
	return f.messages, nil
}

func (f *fakeForwardGateway) BotAPICopyMessages(_ context.Context, _ int64, toChatID, fromChatID int64, messageIDs []int, caption string, hasCaption bool, _ []domain.MessageEntity, _, protect bool, _ int, _ int, _ *domain.MessageReplyMarkup) ([]domain.Message, error) {
	f.toChatID, f.fromChatID, f.forwardIDs = toChatID, fromChatID, messageIDs
	f.copyCaption, f.copyHasCap, f.protect = caption, hasCaption, protect
	if f.callErr != nil {
		return nil, f.callErr
	}
	return f.messages, nil
}

func newForwardHandler(gateway *fakeForwardGateway) http.Handler {
	bots := &fakeBotAPIBots{profile: domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}}
	return (&handler{bots: bots, gateway: gateway}).routes()
}

func TestForwardMessage(t *testing.T) {
	gateway := &fakeForwardGateway{
		fakeBotAPIGateway: &fakeBotAPIGateway{self: domain.User{ID: 1001, FirstName: "Bot", Bot: true}},
		messages:          []domain.Message{{ID: 77, Peer: domain.Peer{Type: domain.PeerTypeUser, ID: 7}, From: domain.Peer{Type: domain.PeerTypeUser, ID: 1001}, Date: 1, Body: "hi"}},
	}
	h := newForwardHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "forwardMessage", `{"chat_id":7,"from_chat_id":9,"message_id":5,"protect_content":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if gateway.fromChatID != 9 || gateway.toChatID != 7 || len(gateway.forwardIDs) != 1 || gateway.forwardIDs[0] != 5 || !gateway.protect {
		t.Fatalf("call=%+v", gateway)
	}
	var resp apiResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	var msg map[string]any
	_ = json.Unmarshal(resp.Result, &msg)
	if msg["message_id"].(float64) != 77 {
		t.Fatalf("msg=%#v", msg)
	}
}

func TestForwardMessagesBatch(t *testing.T) {
	gateway := &fakeForwardGateway{
		fakeBotAPIGateway: &fakeBotAPIGateway{self: domain.User{ID: 1001, FirstName: "Bot"}},
		messages:          []domain.Message{{ID: 10}, {ID: 11}},
	}
	h := newForwardHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "forwardMessages", `{"chat_id":7,"from_chat_id":9,"message_ids":[1,2]}`)
	var resp apiResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	var ids []map[string]any
	_ = json.Unmarshal(resp.Result, &ids)
	if len(ids) != 2 || ids[1]["message_id"].(float64) != 11 {
		t.Fatalf("ids=%#v", ids)
	}
}

func TestCopyMessageCaptionOverride(t *testing.T) {
	gateway := &fakeForwardGateway{
		fakeBotAPIGateway: &fakeBotAPIGateway{self: domain.User{ID: 1001, FirstName: "Bot"}},
		messages:          []domain.Message{{ID: 5}},
	}
	h := newForwardHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "copyMessage", `{"chat_id":7,"from_chat_id":9,"message_id":3,"caption":"new caption"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !gateway.copyHasCap || gateway.copyCaption != "new caption" {
		t.Fatalf("caption=%q has=%v", gateway.copyCaption, gateway.copyHasCap)
	}
}

func TestCopyMessagesWithoutCaptionKeepsOriginal(t *testing.T) {
	gateway := &fakeForwardGateway{
		fakeBotAPIGateway: &fakeBotAPIGateway{self: domain.User{ID: 1001, FirstName: "Bot"}},
		messages:          []domain.Message{{ID: 5}},
	}
	h := newForwardHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "copyMessages", `{"chat_id":7,"from_chat_id":9,"message_ids":[3]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if gateway.copyHasCap {
		t.Fatalf("unexpected caption override")
	}
}

func TestForwardMessagesRejectsBadIDs(t *testing.T) {
	gateway := &fakeForwardGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}}
	h := newForwardHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "forwardMessages", `{"chat_id":7,"from_chat_id":9,"message_ids":[]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}
