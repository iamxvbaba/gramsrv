package config

import (
	"os"
	"path/filepath"
	"testing"
)

// TestConfigModeValidation covers CFG §4.1: an unset value is development, the
// two known values are accepted, and anything else fails startup.
func TestConfigModeValidation(t *testing.T) {
	t.Setenv("TELESRV_CONFIG_MODE", "")
	if cfg, err := Load(); err != nil || cfg.ConfigMode != ConfigModeDevelopment {
		t.Fatalf("unset: mode=%q err=%v", cfg.ConfigMode, err)
	}
	t.Setenv("TELESRV_CONFIG_MODE", "production")
	if cfg, err := Load(); err != nil || cfg.ConfigMode != ConfigModeProduction {
		t.Fatalf("production: mode=%q err=%v", cfg.ConfigMode, err)
	}
	t.Setenv("TELESRV_CONFIG_MODE", "bogus")
	if _, err := Load(); err == nil {
		t.Fatal("expected an invalid mode to fail startup")
	}
}

// TestProductionIgnoresEnvFile proves the .env file is honoured in development
// and ignored in production.
func TestProductionIgnoresEnvFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	if err := os.WriteFile(path, []byte("TELESRV_DC=99\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TELESRV_CONFIG", path)

	t.Setenv("TELESRV_CONFIG_MODE", "development")
	dev, err := Load()
	if err != nil {
		t.Fatalf("development load: %v", err)
	}
	if dev.DC != 99 {
		t.Fatalf("development DC = %d, want .env value 99", dev.DC)
	}

	t.Setenv("TELESRV_CONFIG_MODE", "production")
	prod, err := Load()
	if err != nil {
		t.Fatalf("production load: %v", err)
	}
	if prod.DC == 99 {
		t.Fatal("production mode still read the .env file")
	}
}
