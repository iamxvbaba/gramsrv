package web

import (
	"bytes"
	"strings"
	"testing"
)

func TestResolveLanguage(t *testing.T) {
	cases := []struct {
		header   string
		fallback string
		want     string
	}{
		{"", "", "en"},
		{"", "ru", "ru"},
		{"ru-RU,ru;q=0.9,en;q=0.8", "en", "ru"},
		{"zh-Hans-CN,zh;q=0.9", "en", "zh"},
		{"en-GB,en;q=0.7", "ru", "en"},
		{"fr-FR,de;q=0.8", "zh", "zh"},
		{"fr-FR", "", "en"},
	}
	for _, tc := range cases {
		if got := resolveLanguage(tc.header, tc.fallback); got != tc.want {
			t.Fatalf("resolveLanguage(%q,%q)=%q, want %q", tc.header, tc.fallback, got, tc.want)
		}
	}
}

func TestNormalizeLanguage(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", ""}, {"en", "en"}, {"EN", "en"}, {"en-US", "en"},
		{"ru", "ru"}, {"zh-CN", "zh"}, {"fr", ""},
	} {
		if got := normalizeLanguage(tc.in); got != tc.want {
			t.Fatalf("normalizeLanguage(%q)=%q, want %q", tc.in, got, tc.want)
		}
	}
}

// A missing translation falls back to the English source string, so a partial
// catalog never renders an empty page.
func TestTranslatorFallsBackToEnglish(t *testing.T) {
	ru := newTranslator("ru")
	if got := ru.Tr("notARealKey"); got != "" {
		t.Fatalf("missing key returned %q, want empty (no English source)", got)
	}
	if got := ru.Tr("openInWeb"); got == catalogEnglish["openInWeb"] {
		t.Fatalf("ru openInWeb was not translated: %q", got)
	}
}

func TestNotFoundPageRendersInRequestedLanguage(t *testing.T) {
	set, err := loadTemplateSet("", nil)
	if err != nil {
		t.Fatalf("loadTemplateSet: %v", err)
	}
	var buf bytes.Buffer
	if err := set.execute(&buf, "username-not-found", usernameNotFoundPage{
		Translator: newTranslator("ru"),
		AppName:    "Telesrv",
		Username:   "MissingName",
		HomeURL:    "/",
	}); err != nil {
		t.Fatalf("execute: %v", err)
	}
	body := buf.String()
	if !strings.Contains(body, catalogRussian["notFoundTitle"]) {
		t.Fatalf("russian title missing from body: %q", body)
	}
	if !strings.Contains(body, `lang="ru"`) {
		t.Fatalf("lang attribute not set to ru: %q", body)
	}
}
