package config

import "testing"

// TestLoadWithOverridesPrecedence covers the L1 override layer: overrides rank
// above .env and defaults but below the process environment.
func TestLoadWithOverridesPrecedence(t *testing.T) {
	t.Setenv("TELESRV_CONFIG_MODE", "development")
	t.Setenv("TELESRV_DC", "")
	cfg, err := LoadWithOverrides(map[string]string{"TELESRV_DC": "42"})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.DC != 42 {
		t.Fatalf("override DC = %d, want 42", cfg.DC)
	}
	// The process environment still wins.
	t.Setenv("TELESRV_DC", "7")
	cfg, err = LoadWithOverrides(map[string]string{"TELESRV_DC": "42"})
	if err != nil {
		t.Fatalf("load env-wins: %v", err)
	}
	if cfg.DC != 7 {
		t.Fatalf("env should beat override: DC = %d", cfg.DC)
	}
}

// TestValidateOverridesRunsWholeConfigRules proves a candidate that violates a
// cross-cutting rule is rejected (spec 4.4). Enabling serverless without a
// public-link listener is exactly what startup validation forbids.
func TestValidateOverridesRunsWholeConfigRules(t *testing.T) {
	t.Setenv("TELESRV_CONFIG_MODE", "development")
	err := ValidateOverrides(map[string]string{"TELESRV_SERVERLESS_ENABLE": "true"})
	if err == nil {
		t.Fatal("expected serverless-without-listener to be rejected")
	}
	// With the listener set, the same candidate is valid.
	err = ValidateOverrides(map[string]string{
		"TELESRV_SERVERLESS_ENABLE":    "true",
		"TELESRV_PUBLIC_LINK_WEB_ADDR": "127.0.0.1:2401",
	})
	if err != nil {
		t.Fatalf("valid candidate rejected: %v", err)
	}
}
