package domain

import "testing"

// ResolveNewsFeedMode: unset is enabled, valid values are themselves, and a
// non-empty unrecognised value fails closed to disabled.
func TestResolveNewsFeedMode(t *testing.T) {
	cases := []struct {
		in   string
		want NewsFeedMode
	}{
		{"", NewsFeedEnabled},
		{"  ", NewsFeedEnabled},
		{"enabled", NewsFeedEnabled},
		{"PREMIUM", NewsFeedPremium},
		{"disabled", NewsFeedDisabled},
		{"premimum", NewsFeedDisabled},
		{"bogus", NewsFeedDisabled},
	}
	for _, tc := range cases {
		if got := ResolveNewsFeedMode(tc.in); got != tc.want {
			t.Fatalf("ResolveNewsFeedMode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
