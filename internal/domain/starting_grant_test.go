package domain

import "testing"

func TestStartingGrantFingerprint(t *testing.T) {
	base := Authorization{IP: "203.0.113.7", DeviceModel: "Pixel", SystemVersion: "SDK 36", Platform: "Android"}

	if StartingGrantFingerprint(Authorization{}) != "" {
		t.Fatal("empty authorization must yield an empty fingerprint")
	}
	if StartingGrantFingerprint(Authorization{IP: "   "}) != "" {
		t.Fatal("whitespace-only authorization must yield an empty fingerprint")
	}

	fp := StartingGrantFingerprint(base)
	if fp == "" {
		t.Fatal("populated authorization must yield a fingerprint")
	}
	if again := StartingGrantFingerprint(base); again != fp {
		t.Fatalf("fingerprint not stable: %q != %q", again, fp)
	}
	// Field padding is normalized, so cosmetic whitespace cannot dodge the lock.
	padded := base
	padded.IP = " 203.0.113.7 "
	padded.DeviceModel = " Pixel "
	if StartingGrantFingerprint(padded) != fp {
		t.Fatal("whitespace should be trimmed before hashing")
	}

	for name, mutate := range map[string]func(*Authorization){
		"ip":             func(a *Authorization) { a.IP = "203.0.113.8" },
		"device model":   func(a *Authorization) { a.DeviceModel = "iPhone" },
		"system version": func(a *Authorization) { a.SystemVersion = "SDK 35" },
		"platform":       func(a *Authorization) { a.Platform = "iOS" },
	} {
		changed := base
		mutate(&changed)
		if got := StartingGrantFingerprint(changed); got == fp {
			t.Fatalf("changing %s must change the fingerprint", name)
		}
	}
}
