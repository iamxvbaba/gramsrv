package ton

import (
	"strings"
	"testing"
	"time"
)

func TestDefaultConfigIsValidAndOnline(t *testing.T) {
	cfg := DefaultConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config invalid: %v", err)
	}
	if !cfg.UsePublicPool {
		t.Fatal("default config must reach the real network through the public pool")
	}
	if got := cfg.ResolvedConfigURL(); got != MainnetConfigURL {
		t.Fatalf("ResolvedConfigURL = %q, want %q", got, MainnetConfigURL)
	}
}

func TestResolvedConfigURLFollowsNetwork(t *testing.T) {
	for _, tc := range []struct {
		network Network
		want    string
	}{
		{NetworkMainnet, MainnetConfigURL},
		{NetworkTestnet, TestnetConfigURL},
	} {
		cfg := DefaultConfig()
		cfg.Network = tc.network
		if got := cfg.ResolvedConfigURL(); got != tc.want {
			t.Errorf("%s: ResolvedConfigURL = %q, want %q", tc.network, got, tc.want)
		}
	}
	cfg := DefaultConfig()
	cfg.ConfigURL = "https://example.test/global.config.json"
	if got := cfg.ResolvedConfigURL(); got != cfg.ConfigURL {
		t.Fatalf("explicit config URL ignored: %q", got)
	}
}

func TestValidateRefusesSelfHostedWithoutServers(t *testing.T) {
	cfg := DefaultConfig()
	cfg.UsePublicPool = false
	if err := cfg.Validate(); err == nil {
		t.Fatal("self-hosted-only config with no liteservers was accepted")
	}
}

func TestValidateAcceptsSelfHosted(t *testing.T) {
	cfg := DefaultConfig()
	cfg.UsePublicPool = false
	cfg.Liteservers = []Endpoint{{Address: "127.0.0.1:4443", PublicKey: "AAAA"}}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("self-hosted config rejected: %v", err)
	}
}

func TestValidateRejectsBadInput(t *testing.T) {
	cases := map[string]func(*Config){
		"unknown network":  func(c *Config) { c.Network = "devnet" },
		"bad config url":   func(c *Config) { c.ConfigURL = "ftp://example.test/x" },
		"zero timeout":     func(c *Config) { c.RequestTimeout = 0 },
		"negative retries": func(c *Config) { c.MaxRetries = -1 },
		"bad liteserver":   func(c *Config) { c.Liteservers = []Endpoint{{Address: "no-port", PublicKey: "AAAA"}} },
		"empty key":        func(c *Config) { c.Liteservers = []Endpoint{{Address: "127.0.0.1:4443"}} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := DefaultConfig()
			mutate(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatal("invalid config accepted")
			}
		})
	}
}

func TestParseEndpoint(t *testing.T) {
	ep, err := ParseEndpoint(" 127.0.0.1:4443=Zm9vYmFy ")
	if err != nil {
		t.Fatalf("ParseEndpoint: %v", err)
	}
	if ep.Address != "127.0.0.1:4443" || ep.PublicKey != "Zm9vYmFy" {
		t.Fatalf("unexpected endpoint %+v", ep)
	}
	if _, err := ParseEndpoint("127.0.0.1:4443"); err == nil {
		t.Fatal("missing key accepted")
	}
	if _, err := ParseEndpoint("127.0.0.1:4443="); err == nil {
		t.Fatal("empty key accepted")
	}
	if _, err := ParseEndpoint("nope=AAAA"); err == nil {
		t.Fatal("bad host:port accepted")
	}
	// IPv6 requires brackets.
	if _, err := ParseEndpoint("[::1]:4443=AAAA"); err != nil {
		t.Fatalf("bracketed IPv6 rejected: %v", err)
	}
}

func TestParseAddress(t *testing.T) {
	friendly := "EQCD39VS5jcptHL8vMjEXrzGaRcCVYto7HUn4bpAOg8xqB2N"
	if _, err := ParseAddress(friendly); err != nil {
		t.Fatalf("friendly address rejected: %v", err)
	}
	raw := "0:" + strings.Repeat("11", 32)
	if _, err := ParseAddress(raw); err != nil {
		t.Fatalf("raw address rejected: %v", err)
	}
	for _, bad := range []string{"", "  ", "not-an-address", "0:" + strings.Repeat("zz", 32)} {
		if _, err := ParseAddress(bad); err == nil {
			t.Fatalf("bad address %q accepted", bad)
		}
	}
}

func TestNewClientValidates(t *testing.T) {
	if _, err := NewClient(DefaultConfig()); err != nil {
		t.Fatalf("NewClient(default): %v", err)
	}
	bad := DefaultConfig()
	bad.Network = "nope"
	if _, err := NewClient(bad); err == nil {
		t.Fatal("NewClient accepted an invalid config")
	}
}

func TestConfigRetryDefaults(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.MaxRetries <= 0 || cfg.RetryTimeout <= 0 {
		t.Fatal("default retry settings must be positive")
	}
	if cfg.ConnectTimeout != 15*time.Second {
		t.Fatalf("unexpected connect timeout %s", cfg.ConnectTimeout)
	}
}
