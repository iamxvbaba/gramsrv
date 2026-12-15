package botapi

import (
	"encoding/json"
	"net/http"
	"testing"

	"telesrv/internal/domain"
)

func TestParseAPIChatPermissionsMapsSendPlain(t *testing.T) {
	banned, err := parseAPIChatPermissions(`{"can_send_messages":false,"can_send_photos":true}`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !banned.SendPlain || banned.SendMessages {
		t.Fatalf("plain text must use SendPlain, not coarse SendMessages: %+v", banned)
	}
	if banned.SendPhotos {
		t.Fatalf("photos should be allowed: %+v", banned)
	}
	if !banned.SendDocs || !banned.SendVideos {
		t.Fatalf("unlisted media permissions should be denied: %+v", banned)
	}
}

func TestParseAPIChatPermissionsRequiresArgument(t *testing.T) {
	for _, raw := range []string{"", "  "} {
		if _, err := parseAPIChatPermissions(raw); err == nil || err.Error() != "PERMISSIONS_INVALID" {
			t.Fatalf("parse(%q) err = %v, want PERMISSIONS_INVALID", raw, err)
		}
	}
}

func TestAPIChatPermissionsProjectsSendPlain(t *testing.T) {
	allowed := apiChatPermissions(domain.ChannelBannedRights{SendPlain: true})
	if allowed["can_send_messages"] != false || allowed["can_send_photos"] != true {
		t.Fatalf("projection = %#v", allowed)
	}
	coarse := apiChatPermissions(domain.ChannelBannedRights{SendMessages: true})
	if coarse["can_send_messages"] != false || coarse["can_send_photos"] != false {
		t.Fatalf("coarse SendMessages must block everything: %#v", coarse)
	}
}

func TestGetChatMemberPrivateRejectsOutsider(t *testing.T) {
	gateway := &fakeChatAdminGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}}
	h := newChatAdminHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "getChatMember", `{"chat_id":7,"user_id":9}`)
	var resp apiResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if rec.Code != http.StatusBadRequest || resp.Description != "USER_NOT_PARTICIPANT" {
		t.Fatalf("status=%d resp=%+v", rec.Code, resp)
	}
	// The two participants (the peer and the bot itself) are valid.
	for _, uid := range []int{7, 1001} {
		body, _ := json.Marshal(map[string]any{"chat_id": 7, "user_id": uid})
		rec = performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "getChatMember", string(body))
		if rec.Code != http.StatusOK {
			t.Fatalf("participant %d status=%d body=%s", uid, rec.Code, rec.Body.String())
		}
	}
}

func TestForwardSingleRejectsMessageIDs(t *testing.T) {
	gateway := &fakeForwardGateway{fakeBotAPIGateway: &fakeBotAPIGateway{self: domain.User{ID: 1001, FirstName: "Bot"}}, messages: []domain.Message{{ID: 1}}}
	h := newForwardHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "forwardMessage", `{"chat_id":7,"from_chat_id":9,"message_ids":[1,2]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "copyMessages", `{"chat_id":7,"from_chat_id":9,"message_id":1}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("batch method accepted message_id: %d %s", rec.Code, rec.Body.String())
	}
}

func TestSendPollValidation(t *testing.T) {
	gateway := &fakeMediaExtraGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}}
	h := newMediaExtraHandler(gateway)
	cases := []string{
		`{"chat_id":7,"question":"Q","options":["A","B"],"type":"bogus"}`,
		`{"chat_id":7,"question":"Q","options":["A","B"],"explanation":"not a quiz"}`,
	}
	for _, body := range cases {
		rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "sendPoll", body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body=%s status=%d resp=%s", body, rec.Code, rec.Body.String())
		}
	}
	long := make([]byte, domain.MaxPollAnswerTextLength+1)
	for i := range long {
		long[i] = 'a'
	}
	body, _ := json.Marshal(map[string]any{"chat_id": 7, "question": "Q", "options": []string{string(long), "B"}})
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "sendPoll", string(body))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("long plain option status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestEditLiveLocationRejectsInvalidControls(t *testing.T) {
	gateway := &fakeEditGateway{fakeBotAPIGateway: &fakeBotAPIGateway{self: domain.User{ID: 1001, FirstName: "Bot"}}}
	h := newEditHandler(gateway)
	cases := []string{
		`{"chat_id":7,"message_id":4,"latitude":"NaN","longitude":1}`,
		`{"chat_id":7,"message_id":4,"latitude":1,"longitude":"Inf"}`,
		`{"chat_id":7,"message_id":4,"latitude":1,"longitude":1,"horizontal_accuracy":-1}`,
		`{"chat_id":7,"message_id":4,"latitude":1,"longitude":1,"horizontal_accuracy":"bad"}`,
		`{"chat_id":7,"message_id":4,"latitude":1,"longitude":1,"heading":999}`,
		`{"chat_id":7,"message_id":4,"latitude":1,"longitude":1,"proximity_alert_radius":"bad"}`,
	}
	for _, body := range cases {
		rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "editMessageLiveLocation", body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body=%s status=%d resp=%s", body, rec.Code, rec.Body.String())
		}
	}
}

func TestSendMediaGroupCopiesPerEntryMetadata(t *testing.T) {
	gateway := &fakeMediaExtraGateway{fakeBotAPIGateway: &fakeBotAPIGateway{self: domain.User{ID: 1001, FirstName: "Bot"}}}
	h := newMediaExtraHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "sendMediaGroup", `{"chat_id":7,"media":[{"type":"video","media":"https://example.com/a.mp4","width":1280,"height":720,"duration":42},{"type":"audio","media":"https://example.com/a.mp3","duration":180,"title":"Song","performer":"Band"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(gateway.items) != 2 {
		t.Fatalf("items=%d", len(gateway.items))
	}
	video := gateway.items[0].File
	if video.Width != 1280 || video.Height != 720 || video.Duration != 42 {
		t.Fatalf("video metadata = %+v", video)
	}
	audio := gateway.items[1].File
	if audio.Duration != 180 || audio.Title != "Song" || audio.Performer != "Band" {
		t.Fatalf("audio metadata = %+v", audio)
	}
}

func TestCreateInvoiceLinkRejectsBadPrices(t *testing.T) {
	gateway := &fakeStarsGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}}
	h := newStarsHandler(gateway)
	cases := []string{
		`{"title":"T","currency":"XTR","prices":[]}`,
		`{"title":"T","currency":"XTR","prices":[{"label":"T","amount":100},{"label":"T","amount":-50}]}`,
		`{"title":"T","currency":"XTR","prices":[{"label":"T","amount":0}]}`,
	}
	for _, body := range cases {
		rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "createInvoiceLink", body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body=%s status=%d resp=%s", body, rec.Code, rec.Body.String())
		}
	}
}
