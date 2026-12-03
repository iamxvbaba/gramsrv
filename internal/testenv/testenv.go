// Package testenv holds helpers for tests whose assertions depend on the host
// operating system. They are intended for use from _test.go files only.
package testenv

import (
	"runtime"
	"testing"
)

// RequiresPOSIX skips t on Windows for tests that assert POSIX file semantics:
// permission bits (0600/0700), directory fsync, and POSIX path handling. Windows
// does not represent these, and the production code deliberately keeps its POSIX
// checks rather than weakening them, so only the host-dependent assertions are
// skipped.
func RequiresPOSIX(t testing.TB) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX file semantics; skipped on windows")
	}
}

// RequiresLinux skips t off Linux for tests that shell out to Linux-only tools
// (systemctl, etc.) or assert Linux-only filesystem behavior.
func RequiresLinux(t testing.TB) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skipf("requires linux; skipped on %s", runtime.GOOS)
	}
}
