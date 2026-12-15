package botapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"telesrv/internal/domain"
)

type fakeForumTopicGateway struct {
	*fakeBotAPIGateway

	topic        domain.ChannelForumTopic
	created      bool
	createdName  string
	createdColor int
	editTitle    *string
	editEmoji    *int64
	stateTopic   int
	closed       *bool
	hidden       *bool
	deleted      int
}

func (f *fakeForumTopicGateway) BotAPICreateForumTopic(_ context.Context, _ int64, _ int64, name string, iconColor int, _ int64) (domain.ChannelForumTopic, error) {
	f.created, f.createdName, f.createdColor = true, name, iconColor
	topic := f.topic
	if topic.Title == "" {
		topic = domain.ChannelForumTopic{TopicID: 5, Title: name, IconColor: iconColor}
	}
	return topic, nil
}

func (f *fakeForumTopicGateway) BotAPIEditForumTopic(_ context.Context, _ int64, _ int64, _ int, title *string, iconEmojiID *int64) (domain.ChannelForumTopic, error) {
	f.editTitle, f.editEmoji = title, iconEmojiID
	return f.topic, nil
}

func (f *fakeForumTopicGateway) BotAPISetForumTopicState(_ context.Context, _ int64, _ int64, topicID int, closed, hidden *bool) (domain.ChannelForumTopic, error) {
	f.stateTopic, f.closed, f.hidden = topicID, closed, hidden
	return f.topic, nil
}

func (f *fakeForumTopicGateway) BotAPIDeleteForumTopic(_ context.Context, _ int64, _ int64, topicID int) error {
	f.deleted = topicID
	return nil
}

func newForumHandler(gateway *fakeForumTopicGateway) http.Handler {
	bots := &fakeBotAPIBots{profile: domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}}
	return (&handler{bots: bots, gateway: gateway}).routes()
}

func TestCreateForumTopic(t *testing.T) {
	gateway := &fakeForumTopicGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}, topic: domain.ChannelForumTopic{TopicID: 5, Title: "News", IconColor: 0x6FB9F0, IconEmojiID: 123}}
	h := newForumHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "createForumTopic", `{"chat_id":-1000000000055,"name":"News","icon_color":7325168}`)
	if rec.Code != http.StatusOK || !gateway.created {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp apiResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	var topic map[string]any
	_ = json.Unmarshal(resp.Result, &topic)
	if topic["message_thread_id"].(float64) != 5 || topic["name"] != "News" || topic["icon_custom_emoji_id"] != "123" {
		t.Fatalf("topic=%#v", topic)
	}
}

func TestEditForumTopicPassesTitle(t *testing.T) {
	gateway := &fakeForumTopicGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}, topic: domain.ChannelForumTopic{TopicID: 5, Title: "Updated"}}
	h := newForumHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "editForumTopic", `{"chat_id":-1000000000055,"message_thread_id":5,"name":"Updated"}`)
	var resp apiResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.OK || gateway.editTitle == nil || *gateway.editTitle != "Updated" {
		t.Fatalf("body=%s title=%v", rec.Body.String(), gateway.editTitle)
	}
}

func TestForumTopicStateGeneral(t *testing.T) {
	gateway := &fakeForumTopicGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}}
	h := newForumHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "hideGeneralForumTopic", `{"chat_id":-1000000000055}`)
	var resp apiResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.OK || gateway.stateTopic != domain.ForumGeneralTopicID || gateway.hidden == nil || !*gateway.hidden {
		t.Fatalf("body=%s topic=%d hidden=%v", rec.Body.String(), gateway.stateTopic, gateway.hidden)
	}
	rec = performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "closeForumTopic", `{"chat_id":-1000000000055,"message_thread_id":9}`)
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.OK || gateway.stateTopic != 9 || gateway.closed == nil || !*gateway.closed {
		t.Fatalf("close topic=%d closed=%v", gateway.stateTopic, gateway.closed)
	}
}

func TestDeleteForumTopic(t *testing.T) {
	gateway := &fakeForumTopicGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}}
	h := newForumHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "deleteForumTopic", `{"chat_id":-1000000000055,"message_thread_id":11}`)
	var resp apiResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.OK || gateway.deleted != 11 {
		t.Fatalf("body=%s deleted=%d", rec.Body.String(), gateway.deleted)
	}
}

func TestGetForumTopicIconStickers(t *testing.T) {
	gateway := &fakeForumTopicGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}}
	h := newForumHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "getForumTopicIconStickers", `{}`)
	if rec.Code != http.StatusOK || rec.Body.String() == "" {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}
