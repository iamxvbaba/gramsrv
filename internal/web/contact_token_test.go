package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.uber.org/zap"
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
	h := &handler{appName: "Telesrv", contactTokens: fakeContactTokenResolver{userID: 777000}, logger: zap.NewNop()}
	req := httptest.NewRequest(http.MethodGet, "/contact/token-value", nil)
	req.SetPathValue("token", "token-value")
	rec := httptest.NewRecorder()
	h.contactToken(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "tg://user?id=777000") {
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
