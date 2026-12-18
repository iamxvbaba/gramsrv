package botapi

import (
	"net/http"
	"testing"

	"telesrv/internal/domain"
)

func TestAnswerShippingQueryStaysInterfaceBlocked(t *testing.T) {
	bots := &fakeBotAPIBots{profile: domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}}
	h := (&handler{bots: bots}).routes()
	rec := performBotAPIRequest(t, h, bots.profile, "answerShippingQuery", `{}`)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("answerShippingQuery status = %d, want 501 (%s)", rec.Code, rec.Body.String())
	}
	if !containsString(rec.Body.String(), "METHOD_NOT_FOUND") {
		t.Fatalf("answerShippingQuery body = %s, want METHOD_NOT_FOUND", rec.Body.String())
	}
}

func containsString(haystack, needle string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}
