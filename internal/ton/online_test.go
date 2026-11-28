package ton

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestOnlineProbe is the only test here that touches the real network. It is
// opt-in because CI must pass without external services:
//
//	TELESRV_TEST_TON_ONLINE=1 go test ./internal/ton -run TestOnlineProbe -count=1
//
// TELESRV_TEST_TON_NETWORK selects testnet when set to "testnet".
func TestOnlineProbe(t *testing.T) {
	if os.Getenv("TELESRV_TEST_TON_ONLINE") != "1" {
		t.Skip("set TELESRV_TEST_TON_ONLINE=1 to probe the real TON network")
	}
	cfg := DefaultConfig()
	if os.Getenv("TELESRV_TEST_TON_NETWORK") == string(NetworkTestnet) {
		cfg.Network = NetworkTestnet
	}
	client, err := NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := client.Probe(ctx); err != nil {
		t.Fatalf("probe %s: %v", cfg.Network, err)
	}
}
