package domain

import (
	"strings"
	"testing"
)

func TestRenderWelcomeMessageTemplatePlaceholders(t *testing.T) {
	rendered := RenderWelcomeMessageTemplate(
		"Hi {{name}} on {{server_name}}. Device {{device}} / {{os}} / {{app}}. From {{ip}} ({{location}}) at {{time}}.",
		WelcomeMessageValues{
			ServerName: "Telesrv",
			Name:       "Lin So",
			Device:     "20ANA0E1CD",
			OS:         "Windows 10 x64",
			App:        "7.4.4 x64",
			IP:         "203.0.113.7",
			Time:       "2026-11-26 13:28:01 UTC",
		},
	)
	want := "Hi Lin So on Telesrv. Device 20ANA0E1CD / Windows 10 x64 / 7.4.4 x64. From 203.0.113.7 (203.0.113.7) at 2026-11-26 13:28:01 UTC."
	if rendered != want {
		t.Fatalf("rendered=%q, want %q", rendered, want)
	}
	if strings.Contains(rendered, "{{") {
		t.Fatalf("unreplaced placeholder in %q", rendered)
	}
}

// With no values, only {{server_name}} is filled; the login-code template relies
// on this historical behaviour.
func TestRenderWelcomeMessageTemplateServerNameOnly(t *testing.T) {
	rendered := RenderWelcomeMessageTemplate("Welcome to {{server_name}}", WelcomeMessageValues{ServerName: "X"})
	if rendered != "Welcome to X" {
		t.Fatalf("rendered=%q", rendered)
	}
}

// An explicit location wins; otherwise it mirrors the client IP.
func TestRenderWelcomeMessageTemplateLocationFallsBackToIP(t *testing.T) {
	rendered := RenderWelcomeMessageTemplate("[{{location}}]", WelcomeMessageValues{IP: "198.51.100.9"})
	if rendered != "[198.51.100.9]" {
		t.Fatalf("rendered=%q", rendered)
	}
	rendered = RenderWelcomeMessageTemplate("[{{location}}]", WelcomeMessageValues{IP: "198.51.100.9", Location: "Germany"})
	if rendered != "[Germany]" {
		t.Fatalf("rendered=%q", rendered)
	}
}
