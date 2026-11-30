package startinggrant

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestNormalizeIP(t *testing.T) {
	cases := map[string]string{
		"":                "",
		"   ":             "",
		"203.0.113.7":     "203.0.113.7",
		" 203.0.113.7 ":   "203.0.113.7",
		"2001:db8::1":     "2001:db8::1",
		"2001:0db8::0001": "2001:db8::1",
		"not-an-ip":       "not-an-ip",
	}
	for in, want := range cases {
		if got := NormalizeIP(in); got != want {
			t.Errorf("NormalizeIP(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFingerprintKeysOnPepperKindAndIP(t *testing.T) {
	pepper := bytes.Repeat([]byte{7}, PepperBytes)
	if Fingerprint(nil, KindStars, "203.0.113.7") != "" {
		t.Fatal("an empty pepper must yield an empty fingerprint")
	}
	if Fingerprint(pepper, KindStars, "") != "" {
		t.Fatal("an empty IP must yield an empty fingerprint")
	}

	fp := Fingerprint(pepper, KindStars, "203.0.113.7")
	if fp == "" {
		t.Fatal("populated inputs must yield a fingerprint")
	}
	if again := Fingerprint(pepper, KindStars, " 203.0.113.7 "); again != fp {
		t.Fatal("IP spelling/padding must not change the fingerprint")
	}
	if Fingerprint(pepper, KindTON, "203.0.113.7") == fp {
		t.Fatal("different kinds must produce different fingerprints")
	}
	if Fingerprint(pepper, KindStars, "203.0.113.8") == fp {
		t.Fatal("different IPs must produce different fingerprints")
	}
	other := bytes.Repeat([]byte{8}, PepperBytes)
	if Fingerprint(other, KindStars, "203.0.113.7") == fp {
		t.Fatal("different peppers must produce different fingerprints")
	}
}

func TestLoadOrGeneratePepperRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "pepper")
	first, err := LoadOrGeneratePepper(path)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if len(first) != PepperBytes {
		t.Fatalf("pepper length = %d, want %d", len(first), PepperBytes)
	}
	if info, err := os.Stat(path); err != nil {
		t.Fatalf("stat: %v", err)
	} else if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		// Windows does not enforce Unix permission bits.
		t.Fatalf("pepper mode = %v, want 0600", info.Mode().Perm())
	}
	second, err := LoadOrGeneratePepper(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("reloading must return the persisted pepper")
	}
}

func TestLoadOrGeneratePepperRejectsWrongSize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pepper")
	if err := os.WriteFile(path, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrGeneratePepper(path); err == nil {
		t.Fatal("a wrong-sized pepper file must be rejected")
	}
}
