package botapi

import (
	"encoding/json"
	"net/http"
	"testing"

	"telesrv/internal/domain"
)

func TestDefaultAdministratorRightsRoundTrip(t *testing.T) {
	bots := &fakeBotAPIBots{profile: domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}}
	h := (&handler{bots: bots}).routes()
	profile := domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}

	rec := performBotAPIRequest(t, h, profile, "setMyDefaultAdministratorRights", `{"rights":{"can_delete_messages":true,"can_restrict_members":true},"for_channels":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("set status=%d body=%s", rec.Code, rec.Body.String())
	}
	stored := bots.adminRights[true]
	if !stored.DeleteMessages || !stored.BanUsers || stored.ChangeInfo {
		t.Fatalf("stored=%+v", stored)
	}
	rec = performBotAPIRequest(t, h, profile, "getMyDefaultAdministratorRights", `{"for_channels":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("get status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp apiResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	var rights map[string]any
	_ = json.Unmarshal(resp.Result, &rights)
	if rights["can_delete_messages"] != true || rights["can_restrict_members"] != true || rights["can_change_info"] != false {
		t.Fatalf("rights=%#v", rights)
	}
}

func TestGetDefaultAdministratorRightsUnset(t *testing.T) {
	bots := &fakeBotAPIBots{profile: domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}}
	h := (&handler{bots: bots}).routes()
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "getMyDefaultAdministratorRights", `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestSetDefaultAdministratorRightsRejectsBadJSON(t *testing.T) {
	bots := &fakeBotAPIBots{profile: domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}}
	h := (&handler{bots: bots}).routes()
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "setMyDefaultAdministratorRights", `{"rights":"not-an-object"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestCloseAndLogOut(t *testing.T) {
	bots := &fakeBotAPIBots{profile: domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}}
	h := (&handler{bots: bots}).routes()
	for _, method := range []string{"close", "logOut"} {
		rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, method, `{}`)
		var resp apiResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if rec.Code != http.StatusOK || !resp.OK {
			t.Fatalf("%s status=%d body=%s", method, rec.Code, rec.Body.String())
		}
	}
}
