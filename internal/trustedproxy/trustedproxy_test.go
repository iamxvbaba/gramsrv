package trustedproxy

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestZeroValuePolicyTrustsLoopbackOnly(t *testing.T) {
	var policy Policy
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("X-Real-IP", "203.0.113.9")
	if got := policy.ClientIP(req); got != "203.0.113.9" {
		t.Fatalf("loopback proxy client IP = %q", got)
	}

	req.RemoteAddr = "198.51.100.10:1234"
	req.Header.Set("X-Real-IP", "203.0.113.9")
	if got := policy.ClientIP(req); got != "198.51.100.10" {
		t.Fatalf("untrusted peer spoofed client IP = %q", got)
	}
}

func TestPolicyTrustsConfiguredProxyCIDR(t *testing.T) {
	policy, err := New([]string{"10.20.0.0/16"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.RemoteAddr = "10.20.30.40:443"
	req.Header.Set("X-Forwarded-For", "203.0.113.7, 10.20.0.5")
	if got := policy.ClientIP(req); got != "203.0.113.7" {
		t.Fatalf("configured proxy client IP = %q", got)
	}
	// A spoofed leftmost entry is ignored in favor of the rightmost untrusted hop.
	req.Header.Set("X-Forwarded-For", "192.0.2.1, 203.0.113.7, 10.20.0.5")
	if got := policy.ClientIP(req); got != "203.0.113.7" {
		t.Fatalf("spoofed leftmost client IP = %q", got)
	}
	// A client-supplied X-Real-IP must not override a proxy-provided XFF chain.
	req.Header.Set("X-Real-IP", "192.0.2.200")
	if got := policy.ClientIP(req); got != "203.0.113.7" {
		t.Fatalf("spoofed X-Real-IP overrode XFF: %q", got)
	}
}

func TestPolicyRejectsInvalidCIDR(t *testing.T) {
	if _, err := New([]string{"10.0.0.0/33"}); err == nil {
		t.Fatal("invalid CIDR accepted")
	}
}
