package startinggrant

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestNormalizeIPReducesIPv6To56AndKeepsIPv4Host(t *testing.T) {
	cases := map[string]string{
		"":                "",
		"   ":             "",
		"203.0.113.7":     "203.0.113.7",
		" 203.0.113.7 ":   "203.0.113.7",
		"2001:db8::1":     "2001:db8::",
		"2001:0db8::0001": "2001:db8::",
		"2001:db8::abcd":  "2001:db8::",
		"2001:db8:0:1::5": "2001:db8::",
		"2001:db8:0:1::6": "2001:db8::",
		"2001:db8:0:2::1": "2001:db8::",
		"2001:db8:1:2::1": "2001:db8:1::",
		"2001:db8:2:1::1": "2001:db8:2::",
		"not-an-ip":       "",
		"999.999.999.999": "",
	}
	for in, want := range cases {
		if got := NormalizeIP(in); got != want {
			t.Errorf("NormalizeIP(%q) = %q, want %q", in, got, want)
		}
	}
	// Every host inside one /56 -- including different /64s -- must collapse to
	// the same key, while a different /56 stays distinct.
	if NormalizeIP("2001:db8:1:2::1") != NormalizeIP("2001:db8:1:ff:ffff::9") {
		t.Fatal("hosts in the same /56 must share one key")
	}
	if NormalizeIP("2001:db8:1::") == NormalizeIP("2001:db8:2::") {
		t.Fatal("different /56 prefixes must produce different keys")
	}
}

func TestFingerprintKeysOnPepperKindAndAddress(t *testing.T) {
	pepper := bytes.Repeat([]byte{7}, PepperBytes)
	if Fingerprint(nil, KindStars, "203.0.113.7") != "" {
		t.Fatal("an empty pepper must yield an empty fingerprint")
	}
	if Fingerprint(pepper, KindStars, "") != "" {
		t.Fatal("an empty address must yield an empty fingerprint")
	}
	if Fingerprint(pepper, KindStars, "not-an-ip") != "" {
		t.Fatal("an unparseable address must yield an empty fingerprint")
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
		t.Fatal("different addresses must produce different fingerprints")
	}
	if Fingerprint(pepper, KindStars, "2001:db8:1:2::1") != Fingerprint(pepper, KindStars, "2001:db8:1:2::2") {
		t.Fatal("hosts in the same /64 must share one fingerprint")
	}
	other := bytes.Repeat([]byte{8}, PepperBytes)
	if Fingerprint(other, KindStars, "203.0.113.7") == fp {
		t.Fatal("different peppers must produce different fingerprints")
	}
}

func TestLockEnabled(t *testing.T) {
	var nilLock *Lock
	if nilLock.Enabled() {
		t.Fatal("nil lock must be disabled")
	}
	base := Lock{Pepper: bytes.Repeat([]byte{1}, PepperBytes), MaxPerAddress: 3, Window: 90 * 24 * time.Hour}
	if !base.Enabled() {
		t.Fatal("fully configured lock must be enabled")
	}
	for name, mutate := range map[string]func(*Lock){
		"no pepper": func(l *Lock) { l.Pepper = nil },
		"no max":    func(l *Lock) { l.MaxPerAddress = 0 },
		"no window": func(l *Lock) { l.Window = 0 },
	} {
		disabled := base
		mutate(&disabled)
		if disabled.Enabled() {
			t.Fatalf("lock with %s must be disabled", name)
		}
		if disabled.Fingerprint(KindStars, "203.0.113.7") != "" {
			t.Fatalf("disabled lock (%s) must yield no fingerprint", name)
		}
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
