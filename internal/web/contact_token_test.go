package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.uber.org/zap"

	"telesrv/internal/links"
)

type fakeContactTokenResolver struct {
	userID int64
	err    error
}

func (f fakeContactTokenResolver) ResolveContactToken(context.Context, string) (int64, bool, error) {
	if f.err != nil {
		return 0, false, f.err
	}
	if f.userID == 0 {
		return 0, false, nil
	}
	return f.userID, true, nil
}

func TestContactTokenLandingRoute(t *testing.T) {
	appLinks, err := links.NewAppLinkBuilder("owpg", "")
	if err != nil {
		t.Fatalf("app links: %v", err)
	}
	h := &handler{appName: "Telesrv", appLinks: appLinks, contactTokens: fakeContactTokenResolver{userID: 777000}, logger: zap.NewNop()}
	req := httptest.NewRequest(http.MethodGet, "/contact/token-value", nil)
	req.SetPathValue("token", "token-value")
	rec := httptest.NewRecorder()
	h.contactToken(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "tg://user?id=777000") ||
		!strings.Contains(rec.Body.String(), "owpg://user?id=777000") {
		t.Fatalf("contact landing status=%d body=%s", rec.Code, rec.Body.String())
	}

	h.contactTokens = fakeContactTokenResolver{}
	req = httptest.NewRequest(http.MethodGet, "/contact/bad", nil)
	req.SetPathValue("token", "bad")
	rec = httptest.NewRecorder()
	h.contactToken(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("invalid contact token status=%d, want 404", rec.Code)
	}
}

func TestNoPaidMessagesTokenLandingRoute(t *testing.T) {
	h := &handler{appName: "Telesrv", logger: zap.NewNop()}
	req := httptest.NewRequest(http.MethodGet, "/no-paid-messages/npm1_example", nil)
	req.SetPathValue("token", "npm1_example")
	rec := httptest.NewRecorder()
	h.noPaidMessagesToken(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "npm1_example") {
		t.Fatalf("no-paid-messages landing status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control=%q, want no-store", got)
	}

	req = httptest.NewRequest(http.MethodGet, "/no-paid-messages/", nil)
	req.SetPathValue("token", "")
	rec = httptest.NewRecorder()
	h.noPaidMessagesToken(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("empty token status=%d, want 404", rec.Code)
	}
}
