package main

import "testing"

func TestAdminUsesJournald(t *testing.T) {
	t.Setenv("TELESRV_LOG_FORMAT", "")
	t.Setenv("JOURNAL_STREAM", "")
	if adminUsesJournald() {
		t.Fatal("no format and no JOURNAL_STREAM should stay in console mode")
	}

	t.Setenv("JOURNAL_STREAM", "8:12345")
	if !adminUsesJournald() {
		t.Fatal("JOURNAL_STREAM fallback should select journald mode")
	}

	t.Setenv("TELESRV_LOG_FORMAT", "journald")
	if !adminUsesJournald() {
		t.Fatal("explicit journald format should enable journald mode")
	}

	for _, format := range []string{"console", "json"} {
		t.Setenv("TELESRV_LOG_FORMAT", format)
		if adminUsesJournald() {
			t.Fatalf("explicit %s format must override JOURNAL_STREAM", format)
		}
	}
}
