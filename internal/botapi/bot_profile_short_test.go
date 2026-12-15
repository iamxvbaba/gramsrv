package botapi

import (
	"encoding/json"
	"net/http"
	"testing"

	"telesrv/internal/domain"
)

func TestBotAPIShortDescriptionRoundTrip(t *testing.T) {
	bots := &fakeBotAPIBots{profile: domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}}
	h := (&handler{bots: bots}).routes()

	rec := performBotAPIRequest(t, h, bots.profile, "setMyShortDescription", `{"short_description":"Short and sweet"}`)
	if rec.Code != http.StatusOK || bots.about != "Short and sweet" {
		t.Fatalf("setMyShortDescription status=%d body=%s about=%q", rec.Code, rec.Body.String(), bots.about)
	}
	rec = performBotAPIRequest(t, h, bots.profile, "getMyShortDescription", `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("getMyShortDescription status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK     bool `json:"ok"`
		Result struct {
			ShortDescription string `json:"short_description"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.OK || resp.Result.ShortDescription != "Short and sweet" {
		t.Fatalf("getMyShortDescription response=%s", rec.Body.String())
	}
}
