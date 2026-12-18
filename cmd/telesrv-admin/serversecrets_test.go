package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"telesrv/internal/store/memory"
	"telesrv/internal/vault"
)

// fakeVault is an in-memory vault.SecretStore with the same CAS semantics as
// KV v2: a write with a stale cas returns ErrVersionConflict.
type fakeVault struct {
	mu        sync.Mutex
	available bool
	version   int64
	data      map[string]string
	created   time.Time
}

func newFakeVault(available bool) *fakeVault {
	return &fakeVault{available: available, data: map[string]string{}, created: time.Now().UTC()}
}

func (f *fakeVault) Available() bool { return f.available }

func (f *fakeVault) Read(context.Context) (map[string]string, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]string, len(f.data))
	for k, v := range f.data {
		out[k] = v
	}
	return out, f.version, nil
}

func (f *fakeVault) Write(_ context.Context, data map[string]string, cas int64) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if cas != f.version {
		return 0, vault.ErrVersionConflict
	}
	f.version++
	f.data = make(map[string]string, len(data))
	for k, v := range data {
		f.data[k] = v
	}
	f.created = time.Now().UTC()
	return f.version, nil
}

func (f *fakeVault) Metadata(context.Context) (int64, time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.version, f.created, nil
}

func (f *fakeVault) Health(context.Context) error { return nil }

func secretTestServer(t *testing.T, vaultStore vault.SecretStore) (*server, *memory.ServerConfigStore) {
	t.Helper()
	srv, err := newServer(uiConfig{IdentityDir: t.TempDir(), RepoRoot: t.TempDir(), Password: "letmein"}, nil, nil)
	if err != nil {
		t.Fatalf("newServer: %v", err)
	}
	cfg := memory.NewServerConfigStore(nil)
	srv.cfgStore = cfg
	srv.vaultOnce.Do(func() {}) // mark the once as consumed so secretStore() uses vaultStore
	srv.vaultStore = vaultStore
	return srv, cfg
}

func authedRequest(method, target, body string) *http.Request {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	return req.WithContext(context.WithValue(req.Context(), actorKey{}, "admin"))
}

func TestServerSecretsUnavailable(t *testing.T) {
	srv, _ := secretTestServer(t, newFakeVault(false))
	rec := httptest.NewRecorder()
	srv.handleServerSecretsAPI(rec, authedRequest(http.MethodGet, "/api/server/secrets", ""))
	var body struct {
		VaultAvailable bool             `json:"vault_available"`
		Secrets        []map[string]any `json:"secrets"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.VaultAvailable || len(body.Secrets) == 0 {
		t.Fatalf("vault_available=%v secrets=%d", body.VaultAvailable, len(body.Secrets))
	}
	for _, s := range body.Secrets {
		if s["configured"] != false {
			t.Fatalf("secret reported configured without vault: %+v", s)
		}
	}
}

func TestServerSecretWriteRequiresStepUp(t *testing.T) {
	fake := newFakeVault(true)
	srv, _ := secretTestServer(t, fake)
	body := `{"command_id":"","reason":"test","confirm":true,"key":"TELESRV_SMTP_PASSWORD","value":"hunter2","expected_version":0,"password":"wrong"}`
	rec := httptest.NewRecorder()
	srv.handleWriteServerSecretAPI(rec, authedRequest(http.MethodPost, "/api/actions/write-server-secret", body))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(fake.data) != 0 {
		t.Fatal("secret written despite failed step-up")
	}
}

func TestServerSecretWriteAndRedaction(t *testing.T) {
	fake := newFakeVault(true)
	srv, cfg := secretTestServer(t, fake)
	const value = "hunter2-secret"
	body := `{"command_id":"","reason":"rotate smtp","confirm":true,"key":"TELESRV_SMTP_PASSWORD","value":"` + value + `","expected_version":0,"password":"letmein"}`
	rec := httptest.NewRecorder()
	srv.handleWriteServerSecretAPI(rec, authedRequest(http.MethodPost, "/api/actions/write-server-secret", body))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	// The value must never appear in the response.
	if strings.Contains(rec.Body.String(), value) {
		t.Fatalf("response leaked the secret value: %s", rec.Body.String())
	}
	if fake.data["TELESRV_SMTP_PASSWORD"] != value {
		t.Fatalf("value not stored: %+v", fake.data)
	}
	// The audit revision records the key + Vault version only.
	revisions, _, err := cfg.ListRevisions(context.Background(), 10, 0)
	if err != nil || len(revisions) != 1 {
		t.Fatalf("revisions=%d err=%v", len(revisions), err)
	}
	changes, _ := cfg.ListChanges(context.Background(), 1)
	if len(changes) != 1 || changes[0].ConfigKey != "TELESRV_SMTP_PASSWORD" || changes[0].Action != "secret_set" {
		t.Fatalf("changes=%+v", changes)
	}
}

func TestServerSecretWriteCASConflict(t *testing.T) {
	fake := newFakeVault(true)
	fake.version = 5
	srv, _ := secretTestServer(t, fake)
	body := `{"command_id":"","reason":"test","confirm":true,"key":"TELESRV_SMTP_PASSWORD","value":"x","expected_version":3,"password":"letmein"}`
	rec := httptest.NewRecorder()
	srv.handleWriteServerSecretAPI(rec, authedRequest(http.MethodPost, "/api/actions/write-server-secret", body))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestServerSecretRotateGeneratesValue(t *testing.T) {
	fake := newFakeVault(true)
	srv, _ := secretTestServer(t, fake)
	body := `{"command_id":"","reason":"rotate","confirm":true,"key":"TELESRV_ADMIN_SESSION_KEY","expected_version":0,"password":"letmein"}`
	rec := httptest.NewRecorder()
	srv.handleRotateServerSecretAPI(rec, authedRequest(http.MethodPost, "/api/actions/rotate-server-secret", body))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(fake.data["TELESRV_ADMIN_SESSION_KEY"]) != 64 {
		t.Fatalf("rotated value not 32-byte hex: %q", fake.data["TELESRV_ADMIN_SESSION_KEY"])
	}
}

func TestServerSecretDeleteRequiresKeyConfirmation(t *testing.T) {
	fake := newFakeVault(true)
	fake.version = 1
	fake.data["TELESRV_SMTP_PASSWORD"] = "old"
	srv, _ := secretTestServer(t, fake)
	// Wrong confirm_key.
	body := `{"command_id":"","reason":"cleanup","confirm":true,"key":"TELESRV_SMTP_PASSWORD","confirm_key":"nope","expected_version":1,"password":"letmein"}`
	rec := httptest.NewRecorder()
	srv.handleDeleteServerSecretAPI(rec, authedRequest(http.MethodPost, "/api/actions/delete-server-secret", body))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Correct confirmation.
	body = `{"command_id":"","reason":"cleanup","confirm":true,"key":"TELESRV_SMTP_PASSWORD","confirm_key":"TELESRV_SMTP_PASSWORD","expected_version":1,"password":"letmein"}`
	rec = httptest.NewRecorder()
	srv.handleDeleteServerSecretAPI(rec, authedRequest(http.MethodPost, "/api/actions/delete-server-secret", body))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if _, present := fake.data["TELESRV_SMTP_PASSWORD"]; present {
		t.Fatal("secret not deleted")
	}
}

func TestServerSecretRejectsNonSecretKey(t *testing.T) {
	srv, _ := secretTestServer(t, newFakeVault(true))
	body := `{"command_id":"","reason":"test","confirm":true,"key":"TELESRV_LISTEN","value":"x","expected_version":0,"password":"letmein"}`
	rec := httptest.NewRecorder()
	srv.handleWriteServerSecretAPI(rec, authedRequest(http.MethodPost, "/api/actions/write-server-secret", body))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestFixedWindowLimiterPrunesExpiredKeys(t *testing.T) {
	limiter := newFixedWindowLimiter(10, time.Minute)
	old := time.Now().Add(-2 * time.Minute)
	limiter.mu.Lock()
	for i := 0; i < 1000; i++ {
		limiter.hits[fmt.Sprintf("198.51.100.%d", i)] = []time.Time{old}
	}
	limiter.mu.Unlock()

	if !limiter.allow("203.0.113.1") {
		t.Fatal("fresh key was rate-limited")
	}
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	if len(limiter.hits) != 1 {
		t.Fatalf("expired limiter keys were not pruned: %d keys remain", len(limiter.hits))
	}
	if len(limiter.hits["203.0.113.1"]) != 1 {
		t.Fatalf("fresh key hits = %#v", limiter.hits["203.0.113.1"])
	}
}
