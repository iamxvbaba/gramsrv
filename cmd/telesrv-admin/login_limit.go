package main

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// loginAttemptLimiter throttles panel login failures per client IP and
// username. bcrypt cost slows guessing but is not a substitute for an
// explicit attempt budget: without one, an attacker can keep trying
// indefinitely, and a distributed attempt is only bounded by CPU time.
type loginAttemptLimiter struct {
	mu       sync.Mutex
	maxFails int
	window   time.Duration
	lockout  time.Duration
	attempts map[string]*loginAttemptState
	now      func() time.Time
}

type loginAttemptState struct {
	failures    []time.Time
	lockedUntil time.Time
}

func newLoginAttemptLimiter(maxFails int, window, lockout time.Duration) *loginAttemptLimiter {
	return &loginAttemptLimiter{
		maxFails: maxFails,
		window:   window,
		lockout:  lockout,
		attempts: map[string]*loginAttemptState{},
		now:      time.Now,
	}
}

func (l *loginAttemptLimiter) locked(key string) bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	st, ok := l.attempts[key]
	if !ok {
		return false
	}
	return l.now().Before(st.lockedUntil)
}

func (l *loginAttemptLimiter) recordFailure(key string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	st := l.attempts[key]
	if st == nil {
		st = &loginAttemptState{}
		l.attempts[key] = st
	}
	if now.Before(st.lockedUntil) {
		return
	}
	cutoff := now.Add(-l.window)
	kept := st.failures[:0]
	for _, at := range st.failures {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	st.failures = append(kept, now)
	if len(st.failures) >= l.maxFails {
		st.lockedUntil = now.Add(l.lockout)
		st.failures = nil
	}
}

func (l *loginAttemptLimiter) recordSuccess(key string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, key)
}

func loginAttemptKey(r *http.Request, username string) string {
	ip := r.RemoteAddr
	if host, _, err := net.SplitHostPort(ip); err == nil && host != "" {
		ip = host
	}
	return ip + "|" + strings.ToLower(strings.TrimSpace(username))
}
