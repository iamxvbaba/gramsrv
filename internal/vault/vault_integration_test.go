package vault

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"
)

// testClient connects to the Vault named by TELESRV_TEST_VAULT_ADDR (token in
// TELESRV_TEST_VAULT_TOKEN) and skips when unset. It uses a random secret path
// so it never touches a real deployment's data.
func testClient(t *testing.T) *Client {
	t.Helper()
	addr := os.Getenv("TELESRV_TEST_VAULT_ADDR")
	if addr == "" {
		t.Skip("set TELESRV_TEST_VAULT_ADDR to run the Vault integration test")
	}
	var suffix [8]byte
	_, _ = rand.Read(suffix[:])
	client, err := New(context.Background(), Config{
		Addr:       addr,
		Token:      os.Getenv("TELESRV_TEST_VAULT_TOKEN"),
		Namespace:  os.Getenv("TELESRV_TEST_VAULT_NAMESPACE"),
		CACertPath: os.Getenv("TELESRV_TEST_VAULT_CACERT"),
		SecretPath: "telesrv-test/" + hex.EncodeToString(suffix[:]),
	})
	if err != nil {
		t.Fatalf("vault.New: %v", err)
	}
	if !client.Available() {
		t.Fatal("test Vault client is not available (missing token?)")
	}
	return client
}

func TestVaultKVReadWriteCAS(t *testing.T) {
	client := testClient(t)
	ctx := context.Background()

	// Creating with cas=0 yields version 1.
	version, err := client.Write(ctx, map[string]string{"A": "one"}, 0)
	if err != nil {
		t.Fatalf("initial write: %v", err)
	}
	if version != 1 {
		t.Fatalf("initial version = %d, want 1", version)
	}

	data, readVersion, err := client.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if readVersion != 1 || data["A"] != "one" {
		t.Fatalf("read = %v v%d", data, readVersion)
	}

	// A stale cas loses the race.
	if _, err := client.Write(ctx, map[string]string{"A": "two"}, 0); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale write err = %v, want ErrVersionConflict", err)
	}
	// The fresh cas wins.
	if v, err := client.Write(ctx, map[string]string{"A": "two"}, 1); err != nil || v != 2 {
		t.Fatalf("cas write v=%d err=%v", v, err)
	}

	mversion, _, err := client.Metadata(ctx)
	if err != nil || mversion != 2 {
		t.Fatalf("metadata v=%d err=%v", mversion, err)
	}
}

// TestVaultErrorsNeverContainValue proves no error string echoes a secret value.
func TestVaultErrorsNeverContainValue(t *testing.T) {
	client := testClient(t)
	ctx := context.Background()
	const sentinel = "SENTINEL-secret-value-42"
	_, _ = client.Write(ctx, map[string]string{"A": sentinel}, 0)
	// Force a conflict with a stale cas.
	_, err := client.Write(ctx, map[string]string{"A": sentinel}, 0)
	if err == nil {
		t.Fatal("expected a conflict")
	}
	if strings.Contains(err.Error(), sentinel) {
		t.Fatalf("error leaked the value: %v", err)
	}
}
