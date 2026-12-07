package config

import "testing"

// TestCheckUnknownEnv covers CFG-003's runtime half: an unregistered TELESRV_*
// fails in production and is only advisory in development. Dynamic families and
// registered keys are exempt.
func TestCheckUnknownEnv(t *testing.T) {
	t.Setenv("TELESRV_BOGUS_SETTING_XYZ", "1")
	if err := checkUnknownEnv(ConfigModeProduction); err == nil {
		t.Fatal("expected production to reject an unregistered key")
	}
	if err := checkUnknownEnv(ConfigModeDevelopment); err != nil {
		t.Fatalf("development must warn only: %v", err)
	}
	found := false
	for _, k := range unknownEnvKeys() {
		if k == "TELESRV_BOGUS_SETTING_XYZ" {
			found = true
		}
	}
	if !found {
		t.Fatal("bogus key not detected")
	}
	// A dynamic payment family is exempt.
	t.Setenv("TELESRV_PAYMENT_STRIPE_SECRET_KEY", "x")
	for _, k := range unknownEnvKeys() {
		if k == "TELESRV_PAYMENT_STRIPE_SECRET_KEY" {
			t.Fatal("dynamic payment family should be exempt")
		}
	}
	// A registered key is not flagged.
	t.Setenv("TELESRV_LISTEN", "0.0.0.0:2398")
	for _, k := range unknownEnvKeys() {
		if k == "TELESRV_LISTEN" {
			t.Fatal("registered key flagged as unknown")
		}
	}
}
