package config

import "testing"

func TestServerlessConfigDisabledByDefault(t *testing.T) {
	disableDefaultConfigFile(t)
	t.Setenv("TELESRV_SERVERLESS_ENABLE", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ServerlessEnabled {
		t.Fatal("serverless should be disabled by default")
	}
	if cfg.ServerlessBasePath != "/serverless" {
		t.Fatalf("ServerlessBasePath = %q, want /serverless", cfg.ServerlessBasePath)
	}
}

func TestServerlessConfigRequiresPublicLinkListener(t *testing.T) {
	disableDefaultConfigFile(t)
	t.Setenv("TELESRV_SERVERLESS_ENABLE", "true")
	t.Setenv("TELESRV_PUBLIC_LINK_WEB_ADDR", "")

	if _, err := Load(); err == nil {
		t.Fatal("expected an error when serverless is enabled without a public link listener")
	}

	t.Setenv("TELESRV_PUBLIC_LINK_WEB_ADDR", "127.0.0.1:2401")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.ServerlessEnabled || cfg.ServerlessBasePath != "/serverless" {
		t.Fatalf("unexpected config: enabled=%v base=%q", cfg.ServerlessEnabled, cfg.ServerlessBasePath)
	}
}

func TestServerlessConfigRejectsInvalidOrOverlappingSiteBasePath(t *testing.T) {
	disableDefaultConfigFile(t)
	t.Setenv("TELESRV_SERVERLESS_ENABLE", "true")
	t.Setenv("TELESRV_PUBLIC_LINK_WEB_ADDR", "127.0.0.1:2401")
	for _, site := range []string{"app", "/app/", "/serverless", "/serverless/site"} {
		t.Setenv("TELESRV_SERVERLESS_SITE_BASE_PATH", site)
		if _, err := Load(); err == nil {
			t.Fatalf("expected site base path %q to be rejected", site)
		}
	}
}

func TestServerlessConfigValidatesBootstrapToken(t *testing.T) {
	disableDefaultConfigFile(t)
	t.Setenv("TELESRV_SERVERLESS_ENABLE", "true")
	t.Setenv("TELESRV_PUBLIC_LINK_WEB_ADDR", "127.0.0.1:2401")

	t.Setenv("TELESRV_SERVERLESS_TOKEN", "not-a-token")
	if _, err := Load(); err == nil {
		t.Fatal("expected an error for a malformed bootstrap token")
	}

	t.Setenv("TELESRV_SERVERLESS_TOKEN", "app7:s3cret_key")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ServerlessToken != "app7:s3cret_key" {
		t.Fatalf("ServerlessToken = %q", cfg.ServerlessToken)
	}
}
