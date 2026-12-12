package domain

import "testing"

// ResolveNewsFeedMode: unset (zero value) and a non-empty unrecognised value both
// fail closed to disabled; valid values are themselves. The config loader maps an
// unset TELESRV_NEWS_FEED to the enabled default before this is consulted.
func TestResolveNewsFeedMode(t *testing.T) {
	cases := []struct {
		in   string
		want NewsFeedMode
	}{
		{"", NewsFeedDisabled},
		{"  ", NewsFeedDisabled},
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
