package web

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.uber.org/zap"
)

type notFoundData struct {
	Translator
	Username string
	HomeURL  string
	AppName  string
}

func writeCustomTemplate(t *testing.T, dir, name, body string) {
	t.Helper()
	templatesDir := filepath.Join(dir, "templates")
	if err := os.MkdirAll(templatesDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(templatesDir, name+".tmpl"), []byte(body), 0o644); err != nil {
		t.Fatalf("write custom template: %v", err)
	}
}

func TestTemplateSetLoadsAllEmbeddedDefaults(t *testing.T) {
	set, err := loadTemplateSet("", zap.NewNop())
	if err != nil {
		t.Fatalf("loadTemplateSet: %v", err)
	}
	for _, name := range []string{"landing", "username-landing", "username-not-found", "botfather-miniapp", "stickers-miniapp"} {
		if set.defs[name] == nil {
			t.Fatalf("embedded default %q is missing", name)
		}
		if set.active[name] != set.defs[name] {
			t.Fatalf("without a custom dir, %q should be the embedded default", name)
		}
	}
}

func TestTemplateSetUsesCustomOverride(t *testing.T) {
	dir := t.TempDir()
	writeCustomTemplate(t, dir, "username-not-found", `CUSTOM {{.Username}}`)
	set, err := loadTemplateSet(dir, zap.NewNop())
	if err != nil {
		t.Fatalf("loadTemplateSet: %v", err)
	}
	var buf bytes.Buffer
	if err := set.execute(&buf, "username-not-found", notFoundData{Username: "bob"}); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if got := buf.String(); got != "CUSTOM bob" {
		t.Fatalf("override output=%q, want %q", got, "CUSTOM bob")
	}
}

// A custom template that does not compile must not take the page down: the
// embedded default renders instead.
func TestTemplateSetFallsBackOnParseError(t *testing.T) {
	dir := t.TempDir()
	writeCustomTemplate(t, dir, "username-not-found", `{{ this is not valid`)
	set, err := loadTemplateSet(dir, zap.NewNop())
	if err != nil {
		t.Fatalf("loadTemplateSet: %v", err)
	}
	var buf bytes.Buffer
	if err := set.execute(&buf, "username-not-found", notFoundData{Username: "bob", AppName: "T"}); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(buf.String(), "Username not found") {
		t.Fatalf("fallback output does not contain the embedded default: %q", buf.String())
	}
}

// A custom template that compiles but fails at render time (a field the data
// does not have) also falls back, and never emits a partial page.
func TestTemplateSetFallsBackOnExecuteError(t *testing.T) {
	dir := t.TempDir()
	writeCustomTemplate(t, dir, "username-not-found", `before {{.NoSuchField}} after`)
	set, err := loadTemplateSet(dir, zap.NewNop())
	if err != nil {
		t.Fatalf("loadTemplateSet: %v", err)
	}
	var buf bytes.Buffer
	if err := set.execute(&buf, "username-not-found", notFoundData{Username: "bob", AppName: "T"}); err != nil {
		t.Fatalf("execute: %v", err)
	}
	got := buf.String()
	if strings.Contains(got, "before") || strings.Contains(got, "after") {
		t.Fatalf("failed custom render leaked partial output: %q", got)
	}
	if !strings.Contains(got, "Username not found") {
		t.Fatalf("fallback output does not contain the embedded default: %q", got)
	}
}

func TestWriteEmbeddedTemplatesRoundTrips(t *testing.T) {
	dir := t.TempDir()
	if err := WriteEmbeddedTemplates(dir); err != nil {
		t.Fatalf("WriteEmbeddedTemplates: %v", err)
	}
	names, err := EmbeddedTemplateNames()
	if err != nil {
		t.Fatalf("EmbeddedTemplateNames: %v", err)
	}
	if len(names) == 0 {
		t.Fatal("no embedded template names")
	}
	for _, name := range names {
		if _, err := os.Stat(filepath.Join(dir, name+".tmpl")); err != nil {
			t.Fatalf("extracted template %q missing: %v", name, err)
		}
	}
}
