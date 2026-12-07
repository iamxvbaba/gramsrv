package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"telesrv/internal/config"
	"telesrv/internal/store"
	"telesrv/internal/store/memory"
)

func configTestServer(t *testing.T) (*server, *memory.ServerConfigStore) {
	t.Helper()
	srv, err := newServer(uiConfig{IdentityDir: t.TempDir(), RepoRoot: t.TempDir()}, nil, nil)
	if err != nil {
		t.Fatalf("newServer: %v", err)
	}
	st := memory.NewServerConfigStore(config.FeatureFor)
	srv.cfgStore = st
	return srv, st
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder, dst any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), dst); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
}

func TestServerConfigReadRedactsSecrets(t *testing.T) {
	srv, _ := configTestServer(t)
	rec := httptest.NewRecorder()
	srv.handleServerConfigAPI(rec, httptest.NewRequest(http.MethodGet, "/api/server/config", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Version int64             `json:"version"`
		Fields  []configFieldJSON `json:"fields"`
	}
	decodeBody(t, rec, &body)
	if len(body.Fields) < 100 {
		t.Fatalf("fields = %d, want the full registry", len(body.Fields))
	}
	var sawSecret bool
	for _, f := range body.Fields {
		if f.Secret {
			sawSecret = true
			if f.Value != "" || f.Configured {
				t.Fatalf("secret %s exposed value=%q configured=%v", f.Key, f.Value, f.Configured)
			}
		}
	}
	if !sawSecret {
		t.Fatal("no secret fields in response")
	}
}

func TestServerConfigPatchRejectsBadInput(t *testing.T) {
	srv, _ := configTestServer(t)
	cases := []struct {
		name string
		body string
	}{
		{"unknown key", `{"expected_version":0,"changes":{"TELESRV_NOPE":"x"}}`},
		{"secret key", `{"expected_version":0,"changes":{"TELESRV_SMTP_PASSWORD":"x"}}`},
		{"bootstrap key", `{"expected_version":0,"changes":{"TELESRV_CONFIG_MODE":"production"}}`},
		{"bad bool", `{"expected_version":0,"changes":{"TELESRV_STRICT_DC_CHECK":"maybe"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPatch, "/api/server/config", strings.NewReader(tc.body))
			srv.handlePatchServerConfigAPI(rec, req)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestServerConfigApplyConflictAndExport(t *testing.T) {
	srv, _ := configTestServer(t)

	apply := func(version int64, changes string) int {
		body := `{"command_id":"","reason":"test","confirm":true,"expected_version":` +
			jsonNumber(version) + `,"changes":` + changes + `}`
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/actions/apply-server-config", strings.NewReader(body))
		srv.handleApplyServerConfigAPI(rec, req)
		return rec.Code
	}

	if code := apply(0, `{"TELESRV_LISTEN":"0.0.0.0:2398"}`); code != http.StatusOK {
		t.Fatalf("apply status = %d", code)
	}
	// Stale expected version.
	if code := apply(0, `{"TELESRV_LISTEN":"0.0.0.0:2599"}`); code != http.StatusConflict {
		t.Fatalf("stale apply status = %d, want 409", code)
	}

	rec := httptest.NewRecorder()
	srv.handleServerConfigExportAPI(rec, httptest.NewRequest(http.MethodGet, "/api/server/config/export", nil))
	var body struct {
		Version int64             `json:"version"`
		Values  map[string]string `json:"values"`
	}
	decodeBody(t, rec, &body)
	if body.Version != 1 {
		t.Fatalf("version = %d, want 1", body.Version)
	}
	if body.Values["TELESRV_LISTEN"] != "0.0.0.0:2398" {
		t.Fatalf("override not applied: %q", body.Values["TELESRV_LISTEN"])
	}
	// Every secret is redacted on the export path.
	for _, spec := range config.Registry() {
		if spec.Secret && body.Values[spec.Key] != "[REDACTED]" {
			t.Fatalf("secret %s exported as %q", spec.Key, body.Values[spec.Key])
		}
	}
}

func TestServerConfigHistoryAndRollback(t *testing.T) {
	srv, _ := configTestServer(t)
	apply := func(version int64, changes string) {
		body := `{"command_id":"","reason":"test","confirm":true,"expected_version":` +
			jsonNumber(version) + `,"changes":` + changes + `}`
		rec := httptest.NewRecorder()
		srv.handleApplyServerConfigAPI(rec, httptest.NewRequest(http.MethodPost, "/api/actions/apply-server-config", strings.NewReader(body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("apply status=%d body=%s", rec.Code, rec.Body.String())
		}
	}
	apply(0, `{"TELESRV_LISTEN":"0.0.0.0:2398"}`)
	apply(1, `{"TELESRV_LISTEN":"0.0.0.0:2599"}`)

	rollback := `{"command_id":"","reason":"revert","confirm":true,"expected_version":2,"target_version":1}`
	rec := httptest.NewRecorder()
	srv.handleRollbackServerConfigAPI(rec, httptest.NewRequest(http.MethodPost, "/api/actions/rollback-server-config", strings.NewReader(rollback)))
	if rec.Code != http.StatusOK {
		t.Fatalf("rollback status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	srv.handleServerConfigHistoryAPI(rec, httptest.NewRequest(http.MethodGet, "/api/server/config/history?limit=10", nil))
	var body struct {
		Revisions []struct {
			Version int64 `json:"version"`
		} `json:"revisions"`
	}
	decodeBody(t, rec, &body)
	if len(body.Revisions) != 3 {
		t.Fatalf("revisions = %d, want 3 (rollback is a new revision)", len(body.Revisions))
	}

	rec = httptest.NewRecorder()
	srv.handleServerConfigExportAPI(rec, httptest.NewRequest(http.MethodGet, "/api/server/config/export", nil))
	var export struct {
		Values map[string]string `json:"values"`
	}
	decodeBody(t, rec, &export)
	if export.Values["TELESRV_LISTEN"] != "0.0.0.0:2398" {
		t.Fatalf("rollback did not restore value: %q", export.Values["TELESRV_LISTEN"])
	}
}

func TestServerFeaturesExposeCatalog(t *testing.T) {
	srv, _ := configTestServer(t)
	rec := httptest.NewRecorder()
	srv.handleServerFeaturesAPI(rec, httptest.NewRequest(http.MethodGet, "/api/server/features", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Features []featureJSON `json:"features"`
	}
	decodeBody(t, rec, &body)
	if len(body.Features) < 50 {
		t.Fatalf("features = %d, want the full catalog", len(body.Features))
	}
}

func TestTestFeatureNoCheck(t *testing.T) {
	srv, _ := configTestServer(t)
	rec := httptest.NewRecorder()
	srv.handleTestFeatureAPI(rec, httptest.NewRequest(http.MethodPost, "/api/actions/test-feature",
		strings.NewReader(`{"feature":"logging"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Status string `json:"status"`
	}
	decodeBody(t, rec, &body)
	if body.Status != "healthy" {
		t.Fatalf("status=%q", body.Status)
	}
}

func TestServerSecretsMetadataHasNoValues(t *testing.T) {
	srv, _ := configTestServer(t)
	rec := httptest.NewRecorder()
	srv.handleServerSecretsAPI(rec, httptest.NewRequest(http.MethodGet, "/api/server/secrets", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	var body struct {
		Secrets []map[string]any `json:"secrets"`
	}
	decodeBody(t, rec, &body)
	if len(body.Secrets) == 0 {
		t.Fatal("no secret metadata")
	}
	for _, s := range body.Secrets {
		if _, hasValue := s["value"]; hasValue {
			t.Fatalf("secret metadata carries a value: %+v", s)
		}
	}
}

func jsonNumber(n int64) string { return strconv.FormatInt(n, 10) }

// TestBuildConfigFieldEnvironmentPinned proves the UI surfaces the environment
// value when it outranks a saved override, instead of pretending the override
// is in effect.
func TestBuildConfigFieldEnvironmentPinned(t *testing.T) {
	t.Setenv("TELESRV_LISTEN", "10.0.0.1:9999")
	spec, ok := config.Lookup("TELESRV_LISTEN")
	if !ok {
		t.Fatal("TELESRV_LISTEN not registered")
	}
	field := buildConfigField(spec, "0.0.0.0:2398", true)
	if field.Source != "environment" || field.Value != "10.0.0.1:9999" {
		t.Fatalf("field = %+v, want environment/10.0.0.1:9999", field)
	}
}

// TestServerConfigApplyRejectsWholeConfigViolation covers spec 4.4: enabling
// serverless without a public-link listener violates a cross-cutting rule the
// loader enforces, so the apply must be refused with 422, not persisted.
func TestServerConfigApplyRejectsWholeConfigViolation(t *testing.T) {
	srv, _ := configTestServer(t)
	body := `{"command_id":"","reason":"test","confirm":true,"expected_version":0,"changes":{"TELESRV_SERVERLESS_ENABLE":"true"}}`
	rec := httptest.NewRecorder()
	srv.handleApplyServerConfigAPI(rec, httptest.NewRequest(http.MethodPost, "/api/actions/apply-server-config", strings.NewReader(body)))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

// TestServerConfigApplyRejectsEnableWithMissingSecrets covers CFG-047: enabling
// a feature that requires secrets is refused server-side while those secrets
// are not configured (no Vault here).
func TestServerConfigApplyRejectsEnableWithMissingSecrets(t *testing.T) {
	srv, _ := configTestServer(t)
	body := `{"command_id":"","reason":"test","confirm":true,"expected_version":0,"changes":{"TELESRV_DONATIONS_ENABLED":"true"}}`
	rec := httptest.NewRecorder()
	srv.handleApplyServerConfigAPI(rec, httptest.NewRequest(http.MethodPost, "/api/actions/apply-server-config", strings.NewReader(body)))
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

// TestRestartPendingClearsAfterAck covers spec 512: a Restart change leaves its
// feature pending until a start records the applied version.
func TestRestartPendingClearsAfterAck(t *testing.T) {
	ctx := context.Background()
	srv, st := configTestServer(t)
	if _, err := st.ApplyRevision(ctx, 0, "a", "port", []store.ConfigChangeInput{
		{Key: "TELESRV_LISTEN", Value: "0.0.0.0:2398", Action: store.ConfigChangeSet, FeatureID: "server-networking"},
	}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	pending, err := srv.restartPendingByFeature(ctx, st)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if !pending["server-networking"] {
		t.Fatalf("expected server-networking restart pending, got %v", pending)
	}
	if err := st.RecordRestartAck(ctx, 1, "telesrv", "startup"); err != nil {
		t.Fatalf("ack: %v", err)
	}
	pending, _ = srv.restartPendingByFeature(ctx, st)
	if pending["server-networking"] {
		t.Fatalf("pending not cleared after ack: %v", pending)
	}
}
