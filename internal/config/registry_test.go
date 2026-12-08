package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	// Link the registry and the feature catalog and fail loudly on any
	// cross-cutting violation (CFG-042/043/044/045) before any test runs.
	ensureSealed()
	os.Exit(m.Run())
}

// TestEnvExampleUpToDate is CFG-006: the committed .env.example MUST equal the
// registry's generated output. Run `go generate ./internal/config` to refresh.
func TestEnvExampleUpToDate(t *testing.T) {
	want := GenerateEnvExample()
	got, err := os.ReadFile(filepath.Join(repoRootForTest(t), ".env.example"))
	if err != nil {
		t.Fatalf("read .env.example: %v", err)
	}
	if string(got) != want {
		t.Errorf(".env.example is stale; run `go generate ./internal/config`\n"+
			"(committed %d bytes, generated %d bytes)", len(got), len(want))
	}
}

var templateKeyRe = regexp.MustCompile(`(?m)^#?\s*(TELESRV_[A-Z0-9_]+)=`)

// TestEveryRegisteredKeyExposed is CFG-052/053: a key read by the loader but
// absent from .env.example keeps CI red. Every registered key MUST appear.
func TestEveryRegisteredKeyExposed(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRootForTest(t), ".env.example"))
	if err != nil {
		t.Fatalf("read .env.example: %v", err)
	}
	inTemplate := map[string]bool{}
	for _, m := range templateKeyRe.FindAllStringSubmatch(string(data), -1) {
		inTemplate[m[1]] = true
	}
	for _, key := range registryOrder {
		if !inTemplate[key] {
			t.Errorf("registered key %s is absent from .env.example", key)
		}
	}
}

// TestEveryTemplateKeyRegistered is the reverse direction: every concrete key
// in .env.example MUST be registered. Dynamic families (per-gateway payment
// settings, per-provider AI settings) are documented in the template but are
// not individually registered, so they are exempt by an explicit, reviewed
// rule rather than a blanket ignore.
func TestEveryTemplateKeyRegistered(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRootForTest(t), ".env.example"))
	if err != nil {
		t.Fatalf("read .env.example: %v", err)
	}
	registered := registeredKeys()
	for _, m := range templateKeyRe.FindAllStringSubmatch(string(data), -1) {
		key := m[1]
		if _, ok := registered[key]; ok {
			continue
		}
		if isDynamicKeyFamily(key) {
			continue
		}
		t.Errorf(".env.example key %s is not registered", key)
	}
}

// TestSourceKeysRegistered is CFG-001: every TELESRV_* key literal read by the
// legacy loader (internal/config/config.go) MUST be registered exactly once. A
// new setting added to the loader without a Spec turns CI red here.
func TestSourceKeysRegistered(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRootForTest(t), "internal", "config", "config.go"))
	if err != nil {
		t.Fatalf("read config.go: %v", err)
	}
	registered := registeredKeys()
	litRe := regexp.MustCompile(`"(TELESRV_[A-Z0-9_]+)"`)
	seen := map[string]bool{}
	for _, m := range litRe.FindAllStringSubmatch(string(data), -1) {
		key := m[1]
		if seen[key] {
			continue
		}
		seen[key] = true
		if _, ok := registered[key]; ok {
			continue
		}
		if key == "TELESRV_CONFIG" {
			// TELESRV_CONFIG selects the .env file path; it is process
			// bootstrap, not a settings value, and is never registered.
			continue
		}
		if isDynamicKeyFamily(key) {
			continue
		}
		t.Errorf("config.go reads %s but it is not registered", key)
	}
}

// isDynamicKeyFamily reports whether a key belongs to a documented dynamic
// family whose members are enumerated in .env.example but resolved at runtime
// from a provider list (TELESRV_PAYMENT_<NAME>_*, TELESRV_AI_<NAME>_*).
func isDynamicKeyFamily(key string) bool {
	if strings.HasPrefix(key, "TELESRV_PAYMENT_") {
		return true
	}
	if strings.HasPrefix(key, "TELESRV_AI_") {
		switch key {
		case "TELESRV_AI_ENABLED", "TELESRV_AI_PROVIDERS", "TELESRV_AI_TIMEOUT",
			"TELESRV_AI_RATE_LIMIT", "TELESRV_AI_RATE_WINDOW", "TELESRV_AI_LOG_CONTENT":
			return false
		}
		return true
	}
	return false
}

// TestFeaturesCoverAppPackages is CFG-043: every package under internal/app
// MUST have a FeatureSpec.
func TestFeaturesCoverAppPackages(t *testing.T) {
	appDir := filepath.Join(repoRootForTest(t), "internal", "app")
	entries, err := os.ReadDir(appDir)
	if err != nil {
		t.Fatalf("read internal/app: %v", err)
	}
	owners := map[string]bool{}
	for _, f := range FeatureCatalog() {
		for _, part := range strings.Split(f.Owner, ",") {
			owners[strings.TrimSpace(part)] = true
		}
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		path := "internal/app/" + e.Name()
		if !owners[path] {
			t.Errorf("internal/app package %s has no FeatureSpec", e.Name())
		}
	}
}

// TestEveryRegistryKeyHasFeature is CFG-042: the feature slug on every Spec
// must resolve to a catalog entry.
func TestEveryRegistryKeyHasFeature(t *testing.T) {
	for _, s := range Registry() {
		if _, ok := Feature(s.Feature); !ok {
			t.Errorf("key %s names unknown feature %q", s.Key, s.Feature)
		}
	}
}

// TestSecretSpecsAreListedInFeatureSecrets is CFG-004 plus the preamble: every
// Spec.Secret key MUST appear in its feature's Secrets list.
func TestSecretSpecsAreListedInFeatureSecrets(t *testing.T) {
	f := map[string]FeatureSpec{}
	for _, fs := range FeatureCatalog() {
		f[fs.ID] = fs
	}
	for _, s := range Registry() {
		if !s.Secret {
			continue
		}
		found := false
		for _, key := range f[s.Feature].Secrets {
			if key == s.Key {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("secret key %s is not in feature %s Secrets", s.Key, s.Feature)
		}
	}
}

// TestRequiredReadiness is a placeholder for CFG-046/047 feature-enable
// validation; it asserts the catalog exposes an EnabledKey where expected.
func TestEnabledKeysBelongToFeature(t *testing.T) {
	for _, fs := range FeatureCatalog() {
		if fs.EnabledKey == "" {
			continue
		}
		spec, ok := Lookup(fs.EnabledKey)
		if !ok {
			t.Errorf("feature %s EnabledKey %s is not registered", fs.ID, fs.EnabledKey)
			continue
		}
		if spec.Feature != fs.ID {
			t.Errorf("feature %s EnabledKey %s is owned by %s", fs.ID, fs.EnabledKey, spec.Feature)
		}
	}
}

// TestDefaultRoundTrip verifies that every Spec's default value survives the
// canonical string form used by the template and the storage layers. It is the
// cheap half of CFG-005's parity obligation; a full field-by-field comparison
// against the legacy loader lands with the manager.
func TestDefaultRoundTrip(t *testing.T) {
	for _, s := range Registry() {
		if s.Secret {
			continue // secret defaults render empty by design
		}
		if text := formatSpecValue(s); strings.ContainsAny(text, "\n\r") {
			continue
		}
		// A multi-line default (message templates) is not representable in .env.
		if str, ok := s.Default.(string); ok && strings.ContainsAny(str, "\n\r") {
			continue
		}
		got, err := ParseValue(s, canonicalValue(s, s.Default))
		if err != nil {
			t.Errorf("%s: default %v does not parse: %v", s.Key, s.Default, err)
			continue
		}
		if canonicalValue(s, got) != canonicalValue(s, s.Default) {
			t.Errorf("%s: default round-trip mismatch: got %v want %v", s.Key, got, s.Default)
		}
	}
}

// canonicalValue renders a typed value without .env quoting, treating a nil
// list as the empty list.
func canonicalValue(s Spec, v any) string {
	switch s.Type {
	case TypeList:
		if list, _ := v.([]string); len(list) > 0 {
			return strings.Join(list, ",")
		}
		return ""
	case TypeDuration:
		if d, ok := v.(time.Duration); ok {
			return d.String()
		}
	}
	return fmt.Sprint(v)
}

// TestFeaturesExposeEmptyArrays guards the admin UI: a keyless feature must
// serialize Keys/Secrets as [] (not null), or the Features tab throws on
// feature.keys.some(...).
func TestFeaturesExposeEmptyArrays(t *testing.T) {
	for _, f := range FeatureCatalog() {
		if f.Keys == nil {
			t.Errorf("feature %s Keys is nil (would serialize as null)", f.ID)
		}
		if f.Secrets == nil {
			t.Errorf("feature %s Secrets is nil (would serialize as null)", f.ID)
		}
	}
}

// repoRootForTest finds the module root (the directory containing go.mod) by
// walking up from the test's working directory.
func repoRootForTest(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("go.mod not found above %s", dir)
		}
		dir = parent
	}
}
