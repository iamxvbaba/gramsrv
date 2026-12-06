package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestServerlessMountStripsBasePath(t *testing.T) {
	var seen string
	stub := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.URL.Path
		w.WriteHeader(http.StatusOK)
	})
	h, err := NewHandler(Config{
		StickerSets:        fakeResolver{},
		PublicBaseURL:      "https://links.example.test",
		Serverless:         stub,
		ServerlessBasePath: "/serverless",
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/serverless/capabilities", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("capabilities status = %d, want 200", rr.Code)
	}
	if seen != "/capabilities" {
		t.Fatalf("serverless handler saw %q, want /capabilities after strip prefix", seen)
	}

	// The subtree mount must not shadow ordinary username links.
	seen = ""
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/someuser", nil))
	if seen != "" {
		t.Fatalf("serverless handler unexpectedly received %q", seen)
	}
}
