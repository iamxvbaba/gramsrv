package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.uber.org/zap"
)

func TestEmojiKeywordsRouteServesSeededJSON(t *testing.T) {
	h := &handler{appName: "Telesrv", logger: zap.NewNop()}
	req := httptest.NewRequest(http.MethodGet, "/emoji/en.json", nil)
	req.SetPathValue("file", "en.json")
	rec := httptest.NewRecorder()
	h.emojiKeywords(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("emoji route status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		LangCode string `json:"lang_code"`
		Version  int    `json:"version"`
		Keywords []any  `json:"keywords"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode emoji JSON: %v", err)
	}
	if payload.LangCode == "" || payload.Version == 0 || len(payload.Keywords) == 0 {
		t.Fatalf("emoji payload = %+v, want seeded keywords", payload)
	}
	req = httptest.NewRequest(http.MethodGet, "/emoji/missing.json", nil)
	req.SetPathValue("file", "missing.json")
	rec = httptest.NewRecorder()
	h.emojiKeywords(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown emoji language status = %d, want 404", rec.Code)
	}
}

func TestPaymentCheckoutCSPAllowsSameOriginStatusPolling(t *testing.T) {
	handler := publicSecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/payments/checkout?token=tok", nil))
	csp := rr.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "connect-src 'self'") {
		t.Fatalf("payment checkout CSP = %q, want connect-src 'self' for status polling", csp)
	}
}
