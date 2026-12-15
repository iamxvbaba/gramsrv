package botapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"telesrv/internal/domain"
)

type fakeMediaExtraGateway struct {
	*fakeBotAPIGateway

	items      []domain.BotAPIMediaGroupItem
	diceEmoji  string
	pollInput  domain.BotAPIPollInput
	stoppedID  int
	messages   []domain.Message
	pollResult domain.MessagePoll
}

func (f *fakeMediaExtraGateway) BotAPISendMediaGroup(_ context.Context, _ int64, _ int64, items []domain.BotAPIMediaGroupItem, _, _ bool, _ int, _ int) ([]domain.Message, error) {
	f.items = items
	return f.messages, nil
}

func (f *fakeMediaExtraGateway) BotAPISendDice(_ context.Context, _ int64, _ int64, emoticon string, _, _ bool, _ int, _ int) (domain.Message, error) {
	f.diceEmoji = emoticon
	if len(f.messages) > 0 {
		return f.messages[0], nil
	}
	return domain.Message{}, nil
}

func (f *fakeMediaExtraGateway) BotAPISendPoll(_ context.Context, _ int64, _ int64, input domain.BotAPIPollInput, _, _ bool, _ int, _ int) (domain.Message, error) {
	f.pollInput = input
	return f.messages[0], nil
}

func (f *fakeMediaExtraGateway) BotAPIStopPoll(_ context.Context, _ int64, _ int64, messageID int) (domain.MessagePoll, error) {
	f.stoppedID = messageID
	return f.pollResult, nil
}

func pollTestMessage(poll *domain.MessagePoll) domain.Message {
	return domain.Message{
		ID: 12, Peer: domain.Peer{Type: domain.PeerTypeUser, ID: 7},
		From: domain.Peer{Type: domain.PeerTypeUser, ID: 1001}, Date: 1,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPoll, Poll: poll},
	}
}

func newMediaExtraHandler(gateway *fakeMediaExtraGateway) http.Handler {
	bots := &fakeBotAPIBots{profile: domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}}
	return (&handler{bots: bots, gateway: gateway}).routes()
}

func TestSendDice(t *testing.T) {
	gateway := &fakeMediaExtraGateway{
		fakeBotAPIGateway: &fakeBotAPIGateway{self: domain.User{ID: 1001, FirstName: "Bot", Bot: true}},
		messages:          []domain.Message{{ID: 9, Peer: domain.Peer{Type: domain.PeerTypeUser, ID: 7}, From: domain.Peer{Type: domain.PeerTypeUser, ID: 1001}, Date: 1, Media: &domain.MessageMedia{Kind: domain.MessageMediaKindDice, Dice: &domain.MessageDice{Emoticon: "🎲", Value: 3}}}},
	}
	h := newMediaExtraHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "sendDice", `{"chat_id":7,"emoji":"🎲"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp apiResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	var msg map[string]any
	_ = json.Unmarshal(resp.Result, &msg)
	dice := msg["dice"].(map[string]any)
	if dice["value"].(float64) != 3 {
		t.Fatalf("msg=%#v", msg)
	}
}

func TestSendPollParsesOptions(t *testing.T) {
	gateway := &fakeMediaExtraGateway{
		fakeBotAPIGateway: &fakeBotAPIGateway{self: domain.User{ID: 1001, FirstName: "Bot", Bot: true}},
		messages:          []domain.Message{pollTestMessage(&domain.MessagePoll{ID: 1, Question: "Q", PublicVoters: true, Answers: []domain.MessagePollAnswer{{Text: "A", Option: []byte("1")}, {Text: "B", Option: []byte("2")}}})},
	}
	h := newMediaExtraHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "sendPoll", `{"chat_id":7,"question":"Q","options":["A","B"],"type":"quiz","correct_option_id":1}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !gateway.pollInput.Quiz || gateway.pollInput.CorrectOptionID != 1 || len(gateway.pollInput.Answers) != 2 {
		t.Fatalf("input=%+v", gateway.pollInput)
	}
	if !gateway.pollInput.Anonymous {
		t.Fatalf("poll must default to anonymous")
	}
}

func TestSendPollRejectsQuizWithoutAnswer(t *testing.T) {
	gateway := &fakeMediaExtraGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}}
	h := newMediaExtraHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "sendPoll", `{"chat_id":7,"question":"Q","options":["A","B"],"type":"quiz"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestSendPollAnonymousFalse(t *testing.T) {
	gateway := &fakeMediaExtraGateway{
		fakeBotAPIGateway: &fakeBotAPIGateway{self: domain.User{ID: 1001, FirstName: "Bot", Bot: true}},
		messages:          []domain.Message{pollTestMessage(&domain.MessagePoll{ID: 1, Answers: []domain.MessagePollAnswer{{Text: "A", Option: []byte("1")}, {Text: "B", Option: []byte("2")}}})},
	}
	h := newMediaExtraHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "sendPoll", `{"chat_id":7,"question":"Q","options":["A","B"],"is_anonymous":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if gateway.pollInput.Anonymous {
		t.Fatalf("is_anonymous=false must be honoured")
	}
}

func TestStopPoll(t *testing.T) {
	gateway := &fakeMediaExtraGateway{
		fakeBotAPIGateway: &fakeBotAPIGateway{self: domain.User{ID: 1001, FirstName: "Bot", Bot: true}},
		pollResult:        domain.MessagePoll{ID: 5, Question: "Q", Closed: true, Answers: []domain.MessagePollAnswer{{Text: "A", Option: []byte("1")}, {Text: "B", Option: []byte("2")}}},
	}
	h := newMediaExtraHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "stopPoll", `{"chat_id":7,"message_id":12}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp apiResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	var poll map[string]any
	_ = json.Unmarshal(resp.Result, &poll)
	if poll["is_closed"] != true {
		t.Fatalf("poll=%#v", poll)
	}
}

func TestSendMediaGroup(t *testing.T) {
	gateway := &fakeMediaExtraGateway{
		fakeBotAPIGateway: &fakeBotAPIGateway{self: domain.User{ID: 1001, FirstName: "Bot", Bot: true}},
		messages: []domain.Message{
			{ID: 1, Peer: domain.Peer{Type: domain.PeerTypeUser, ID: 7}, From: domain.Peer{Type: domain.PeerTypeUser, ID: 1001}, Date: 1, Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto, Photo: &domain.Photo{ID: 1}}},
			{ID: 2, Peer: domain.Peer{Type: domain.PeerTypeUser, ID: 7}, From: domain.Peer{Type: domain.PeerTypeUser, ID: 1001}, Date: 1, Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto, Photo: &domain.Photo{ID: 2}}},
		},
	}
	h := newMediaExtraHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "sendMediaGroup", `{"chat_id":7,"media":[{"type":"photo","media":"https://example.com/a.jpg"},{"type":"photo","media":"https://example.com/b.jpg"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(gateway.items) != 2 || gateway.items[0].Kind != "photo" || gateway.items[0].File.RemoteURL != "https://example.com/a.jpg" {
		t.Fatalf("items=%+v", gateway.items)
	}
}
