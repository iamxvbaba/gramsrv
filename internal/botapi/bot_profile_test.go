package botapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"telesrv/internal/domain"
)

func TestBotAPIProfileNameAndDescription(t *testing.T) {
	bots := &fakeBotAPIBots{profile: domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}}
	h := (&handler{bots: bots}).routes()

	rec := performBotAPIRequest(t, h, bots.profile, "setMyName", `{"name":"Echo Bot"}`)
	if rec.Code != http.StatusOK || bots.name != "Echo Bot" {
		t.Fatalf("setMyName status=%d body=%s name=%q", rec.Code, rec.Body.String(), bots.name)
	}

	rec = performBotAPIRequest(t, h, bots.profile, "getMyName", `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("getMyName status=%d body=%s", rec.Code, rec.Body.String())
	}
	var nameResponse struct {
		OK     bool `json:"ok"`
		Result struct {
			Name string `json:"name"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &nameResponse); err != nil {
		t.Fatalf("decode getMyName response: %v", err)
	}
	if !nameResponse.OK || nameResponse.Result.Name != "Echo Bot" {
		t.Fatalf("getMyName response=%s", rec.Body.String())
	}

	rec = performBotAPIRequest(t, h, bots.profile, "setMyDescription", `{"description":"Answers instantly"}`)
	if rec.Code != http.StatusOK || bots.description != "Answers instantly" {
		t.Fatalf("setMyDescription status=%d body=%s description=%q", rec.Code, rec.Body.String(), bots.description)
	}

	rec = performBotAPIRequest(t, h, bots.profile, "getMyDescription", `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("getMyDescription status=%d body=%s", rec.Code, rec.Body.String())
	}
	var descriptionResponse struct {
		OK     bool `json:"ok"`
		Result struct {
			Description string `json:"description"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &descriptionResponse); err != nil {
		t.Fatalf("decode getMyDescription response: %v", err)
	}
	if !descriptionResponse.OK || descriptionResponse.Result.Description != "Answers instantly" {
		t.Fatalf("getMyDescription response=%s", rec.Body.String())
	}

	rec = performBotAPIRequest(t, h, bots.profile, "setMyName", `{"name":"  "}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("setMyName empty status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = performBotAPIRequest(t, h, bots.profile, "setMyDescription", `{"description":"x","language_code":"en"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "BOT_PROFILE_LANGUAGE_UNSUPPORTED") {
		t.Fatalf("setMyDescription language status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestBotAPISetDescriptionAbsentKeepsValue(t *testing.T) {
	bots := &fakeBotAPIBots{
		profile:     domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"},
		description: "keep me",
		about:       "keep short",
	}
	h := (&handler{bots: bots}).routes()

	rec := performBotAPIRequest(t, h, bots.profile, "setMyDescription", `{}`)
	if rec.Code != http.StatusOK || bots.description != "keep me" {
		t.Fatalf("setMyDescription absent status=%d body=%s description=%q", rec.Code, rec.Body.String(), bots.description)
	}
	rec = performBotAPIRequest(t, h, bots.profile, "setMyShortDescription", `{}`)
	if rec.Code != http.StatusOK || bots.about != "keep short" {
		t.Fatalf("setMyShortDescription absent status=%d body=%s about=%q", rec.Code, rec.Body.String(), bots.about)
	}
	// An explicit empty value still clears.
	rec = performBotAPIRequest(t, h, bots.profile, "setMyDescription", `{"description":""}`)
	if rec.Code != http.StatusOK || bots.description != "" {
		t.Fatalf("setMyDescription empty status=%d body=%s description=%q", rec.Code, rec.Body.String(), bots.description)
	}
}
