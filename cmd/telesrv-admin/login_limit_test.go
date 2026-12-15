package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLoginAttemptLimiterLocksAfterMaxFailures(t *testing.T) {
	now := time.Unix(1700000000, 0)
	l := newLoginAttemptLimiter(3, 10*time.Minute, 15*time.Minute)
	l.now = func() time.Time { return now }
	key := "203.0.113.7|admin"

	l.recordFailure(key)
	l.recordFailure(key)
	if l.locked(key) {
		t.Fatal("locked after 2 failures, want unlocked until max")
	}
	l.recordFailure(key)
	if !l.locked(key) {
		t.Fatal("not locked after 3 failures")
	}

	// Lockout expires even though the failures are still inside the window.
	now = now.Add(16 * time.Minute)
	if l.locked(key) {
		t.Fatal("still locked after lockout passed")
	}
}

func TestLoginAttemptLimiterSuccessClearsAndKeysIsolate(t *testing.T) {
	now := time.Unix(1700000000, 0)
	l := newLoginAttemptLimiter(2, 10*time.Minute, time.Minute)
	l.now = func() time.Time { return now }

	l.recordFailure("ip1|alice")
	l.recordFailure("ip1|alice")
	if !l.locked("ip1|alice") {
		t.Fatal("alice/ip1 should be locked")
	}
	if l.locked("ip2|alice") {
		t.Fatal("alice from another IP must not be locked")
	}
	if l.locked("ip1|bob") {
		t.Fatal("bob from same IP must not be locked")
	}

	l.recordSuccess("ip1|alice")
	if l.locked("ip1|alice") {
		t.Fatal("successful login must clear the failure state")
	}

	// Failures older than the window do not count toward the lockout.
	l.recordFailure("ip3|carol")
	now = now.Add(11 * time.Minute)
	l.recordFailure("ip3|carol")
	if l.locked("ip3|carol") {
		t.Fatal("stale failure outside the window counted toward lockout")
	}
}

func TestLoginAttemptKeyUsesRemoteAddrAndLowerUsername(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{}`))
	req.RemoteAddr = "203.0.113.9:54321"
	if got, want := loginAttemptKey(req, "  Admin "), "203.0.113.9|admin"; got != want {
		t.Fatalf("loginAttemptKey = %q, want %q", got, want)
	}
}
