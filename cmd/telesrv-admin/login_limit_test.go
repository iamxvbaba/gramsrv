package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAdminLoginRateLimitUsesTrustedProxyClientIP(t *testing.T) {
	srv, err := newServer(uiConfig{
		SessionKey:        []byte(testSessionKey),
		Password:          "letmein",
		TrustedProxyCIDRs: []string{"10.0.0.0/8"},
	}, nil, nil)
	if err != nil {
		t.Fatalf("newServer: %v", err)
	}
	h := srv.routes()
	attempt := func(remoteAddr, realIP string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"username":"admin","secret":"wrong"}`))
		req.RemoteAddr = remoteAddr
		if realIP != "" {
			req.Header.Set("X-Real-IP", realIP)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	// Ten failures from client 203.0.113.1 through a trusted proxy exhaust only
	// that client's bucket, not the shared proxy address.
	for i := 0; i < 10; i++ {
		if code := attempt("10.0.0.5:4321", "203.0.113.1"); code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i+1, code)
		}
	}
	if code := attempt("10.0.0.5:4321", "203.0.113.1"); code != http.StatusTooManyRequests {
		t.Fatalf("over-budget status = %d, want 429", code)
	}
	if code := attempt("10.0.0.5:4321", "203.0.113.2"); code != http.StatusUnauthorized {
		t.Fatalf("other client behind same proxy status = %d, want 401 (independent bucket)", code)
	}

	// A direct untrusted peer cannot rotate its forwarding header to dodge the
	// per-peer bucket.
	for i := 0; i < 10; i++ {
		if code := attempt("198.51.100.9:5555", "203.0.113.3"); code != http.StatusUnauthorized {
			t.Fatalf("direct attempt %d status = %d, want 401", i+1, code)
		}
	}
	if code := attempt("198.51.100.9:5555", "203.0.113.4"); code != http.StatusTooManyRequests {
		t.Fatalf("direct spoofed header status = %d, want 429", code)
	}
}
