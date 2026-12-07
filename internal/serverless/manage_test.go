package serverless

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

type envelopeT struct {
	OK          bool            `json:"ok"`
	ErrorType   string          `json:"error_type"`
	Description string          `json:"description"`
	Result      json.RawMessage `json:"result"`
	Parameters  map[string]any  `json:"parameters"`
}

func newTestServer(t *testing.T) *Server {
	t.Helper()
	store := NewMemoryStore()
	if _, err := store.RegisterToken("app1:s3cret", 42); err != nil {
		t.Fatalf("register token: %v", err)
	}
	srv, err := NewServer(Config{Store: store, PublicBaseURL: "https://example.test"})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	return srv
}

func do(t *testing.T, srv *Server, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	if body != nil {
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, reader)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func decodeEnvelope(t *testing.T, rec *httptest.ResponseRecorder) envelopeT {
	t.Helper()
	var env envelopeT
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode envelope %q: %v", rec.Body.String(), err)
	}
	return env
}

func TestCapabilitiesIsPublicAndMatchesBaseline(t *testing.T) {
	srv := newTestServer(t)
	rec := do(t, srv, http.MethodGet, "/capabilities", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	env := decodeEnvelope(t, rec)
	if !env.OK {
		t.Fatalf("capabilities not ok: %s", rec.Body.String())
	}
	var desc capabilityDescriptor
	if err := json.Unmarshal(env.Result, &desc); err != nil {
		t.Fatalf("decode descriptor: %v", err)
	}
	if desc.ProjectSchemaVersion != 1 || len(desc.Directories) != 3 || len(desc.RootFiles) != 1 {
		t.Fatalf("unexpected descriptor: %+v", desc)
	}
	if desc.Directories[1].Name != "handlers" || !desc.Directories[1].Runnable || desc.Directories[1].Nested {
		t.Fatalf("handlers directory mismatch: %+v", desc.Directories[1])
	}
}

func TestManageRequiresTokenAndMatchingApp(t *testing.T) {
	srv := newTestServer(t)
	if rec := do(t, srv, http.MethodGet, "/app1/manage/get", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d, want 401", rec.Code)
	}
	rec := do(t, srv, http.MethodGet, "/app1/manage/get", "app1:wrong", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong secret status = %d, want 401", rec.Code)
	}
	// A valid token for app1 must not authenticate a request against app2.
	rec = do(t, srv, http.MethodGet, "/app2/manage/get", "app1:s3cret", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("app mismatch status = %d, want 401", rec.Code)
	}
	if env := decodeEnvelope(t, rec); env.ErrorType != "UNAUTHORIZED" {
		t.Fatalf("error_type = %q, want UNAUTHORIZED", env.ErrorType)
	}
}

func TestDeployAdvancesRevisionAndGetReflectsIt(t *testing.T) {
	srv := newTestServer(t)

	// A never-deployed app starts at revision 0 with an empty module set.
	rec := do(t, srv, http.MethodGet, "/app1/manage/get", "app1:s3cret", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get status = %d, want 200", rec.Code)
	}
	var initial Snapshot
	if err := json.Unmarshal(decodeEnvelope(t, rec).Result, &initial); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	if initial.Revision != 0 || len(initial.CanonicalModules) != 0 {
		t.Fatalf("initial snapshot = %+v, want empty revision 0", initial)
	}

	rec = do(t, srv, http.MethodPost, "/app1/manage/deploy", "app1:s3cret", map[string]any{
		"manifest":          []string{"handlers/message", "schema"},
		"changed_sources":   map[string]string{"handlers/message": "export default async () => {}", "schema": "export const t = 1"},
		"expected_revision": 0,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("deploy status = %d body=%s", rec.Code, rec.Body.String())
	}
	env := decodeEnvelope(t, rec)
	if !env.OK {
		t.Fatalf("deploy not ok: %s", rec.Body.String())
	}
	var deployed struct {
		Revision         int64             `json:"revision"`
		CanonicalModules map[string]string `json:"canonical_modules"`
	}
	if err := json.Unmarshal(env.Result, &deployed); err != nil {
		t.Fatalf("decode deploy result: %v", err)
	}
	if deployed.Revision != 1 {
		t.Fatalf("revision = %d, want 1", deployed.Revision)
	}
	if deployed.CanonicalModules["schema"] != "export const t = 1" {
		t.Fatalf("schema source not stored: %+v", deployed.CanonicalModules)
	}
}

func TestDeployRevisionMismatchConflicts(t *testing.T) {
	srv := newTestServer(t)
	deploy := func() *httptest.ResponseRecorder {
		return do(t, srv, http.MethodPost, "/app1/manage/deploy", "app1:s3cret", map[string]any{
			"manifest":          []string{"schema"},
			"changed_sources":   map[string]string{"schema": "export const t = 1"},
			"expected_revision": 0,
		})
	}
	if rec := deploy(); rec.Code != http.StatusOK {
		t.Fatalf("first deploy status = %d body=%s", rec.Code, rec.Body.String())
	}
	rec := deploy()
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale deploy status = %d, want 409 body=%s", rec.Code, rec.Body.String())
	}
	env := decodeEnvelope(t, rec)
	if env.ErrorType != "REVISION_MISMATCH" {
		t.Fatalf("error_type = %q, want REVISION_MISMATCH", env.ErrorType)
	}
	if got, ok := env.Parameters["current_revision"].(float64); !ok || got != 1 {
		t.Fatalf("parameters.current_revision = %v, want 1", env.Parameters["current_revision"])
	}
}

func TestDeployManifestPrunesAbsentModules(t *testing.T) {
	srv := newTestServer(t)
	if rec := do(t, srv, http.MethodPost, "/app1/manage/deploy", "app1:s3cret", map[string]any{
		"manifest":        []string{"schema", "lib/cart"},
		"changed_sources": map[string]string{"schema": "s", "lib/cart": "c"},
	}); rec.Code != http.StatusOK {
		t.Fatalf("seed deploy status = %d body=%s", rec.Code, rec.Body.String())
	}
	// A second deploy without lib/cart deletes it; schema is kept from the store.
	rec := do(t, srv, http.MethodPost, "/app1/manage/deploy", "app1:s3cret", map[string]any{
		"manifest":        []string{"schema"},
		"changed_sources": map[string]string{},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("prune deploy status = %d body=%s", rec.Code, rec.Body.String())
	}
	var result struct {
		CanonicalModules map[string]string `json:"canonical_modules"`
	}
	if err := json.Unmarshal(decodeEnvelope(t, rec).Result, &result); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if _, present := result.CanonicalModules["lib/cart"]; present {
		t.Fatalf("lib/cart should have been pruned: %+v", result.CanonicalModules)
	}
	if result.CanonicalModules["schema"] != "s" {
		t.Fatalf("schema source should be retained: %+v", result.CanonicalModules)
	}
}

func TestDeployRejectsUnknownModuleAndBadNames(t *testing.T) {
	srv := newTestServer(t)
	rec := do(t, srv, http.MethodPost, "/app1/manage/deploy", "app1:s3cret", map[string]any{
		"manifest":        []string{"handlers/message"},
		"changed_sources": map[string]string{},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown module status = %d, want 400", rec.Code)
	}
	rec = do(t, srv, http.MethodPost, "/app1/manage/deploy", "app1:s3cret", map[string]any{
		"manifest":        []string{"handlers/a/b"},
		"changed_sources": map[string]string{"handlers/a/b": "x"},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("nested handler status = %d, want 400", rec.Code)
	}
}

func TestRunUsesEngineAndMatchesCLIShape(t *testing.T) {
	srv := newTestServer(t)
	rec := do(t, srv, http.MethodPost, "/app1/manage/run", "app1:s3cret", map[string]any{
		"module":  "handlers/message",
		"sources": map[string]string{"handlers/message": "export default async () => {}"},
		"args":    map[string]any{"text": "hi"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("run status = %d body=%s", rec.Code, rec.Body.String())
	}
	var result RunResult
	if err := json.Unmarshal(decodeEnvelope(t, rec).Result, &result); err != nil {
		t.Fatalf("decode run result: %v", err)
	}
	if len(result.Log) != 1 || result.Log[0].Level != "wrn" {
		t.Fatalf("expected one warning log, got %+v", result.Log)
	}
	value, ok := result.Result.(map[string]any)
	if !ok || value["stub"] != true {
		t.Fatalf("stub result = %#v", result.Result)
	}
}

func TestRunRejectsNonRunnableModule(t *testing.T) {
	srv := newTestServer(t)
	rec := do(t, srv, http.MethodPost, "/app1/manage/run", "app1:s3cret", map[string]any{
		"module":  "lib/cart",
		"sources": map[string]string{"lib/cart": "export const x = 1"},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestWebhookStatusDerivesAllowedUpdates(t *testing.T) {
	srv := newTestServer(t)
	if rec := do(t, srv, http.MethodPost, "/app1/manage/deploy", "app1:s3cret", map[string]any{
		"manifest": []string{"handlers/message", "handlers/callback_query", "lib/x"},
		"changed_sources": map[string]string{
			"handlers/message": "a", "handlers/callback_query": "b", "lib/x": "c",
		},
	}); rec.Code != http.StatusOK {
		t.Fatalf("deploy status = %d body=%s", rec.Code, rec.Body.String())
	}
	rec := do(t, srv, http.MethodGet, "/app1/manage/webhook", "app1:s3cret", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("webhook status = %d", rec.Code)
	}
	var status struct {
		AllowedUpdates []string `json:"allowed_updates"`
		InSync         bool     `json:"in_sync"`
	}
	if err := json.Unmarshal(decodeEnvelope(t, rec).Result, &status); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !status.InSync || len(status.AllowedUpdates) != 2 ||
		status.AllowedUpdates[0] != "callback_query" || status.AllowedUpdates[1] != "message" {
		t.Fatalf("unexpected webhook status: %+v", status)
	}
}

func TestStaticUploadFlow(t *testing.T) {
	srv := newTestServer(t)
	content := []byte("<html>hi</html>")
	sum := sha256.Sum256(content)
	hash := hex.EncodeToString(sum[:])

	rec := do(t, srv, http.MethodPost, "/app1/manage/static/prepare", "app1:s3cret", map[string]any{
		"manifest": map[string]any{"/index.html": map[string]any{"hash": hash, "size": len(content)}},
		"config":   map[string]any{"spa": true},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("prepare status = %d body=%s", rec.Code, rec.Body.String())
	}
	var prepared StaticPrepare
	if err := json.Unmarshal(decodeEnvelope(t, rec).Result, &prepared); err != nil {
		t.Fatalf("decode prepare: %v", err)
	}
	if len(prepared.Missing) != 1 || prepared.Missing[0] != hash || !isHexHash(prepared.Hash) {
		t.Fatalf("unexpected prepare: %+v", prepared)
	}

	// Wrong bytes must fail the content check.
	put := func(h string, body []byte, bundle string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/app1/manage/static/blob/"+h+"?bundle="+bundle, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer app1:s3cret")
		req.Header.Set("Content-Type", "application/octet-stream")
		out := httptest.NewRecorder()
		srv.ServeHTTP(out, req)
		return out
	}
	if rec := put(hash, []byte("other"), prepared.Hash); rec.Code != http.StatusBadRequest {
		t.Fatalf("hash mismatch status = %d, want 400 body=%s", rec.Code, rec.Body.String())
	}
	if env := decodeEnvelope(t, put(hash, content, prepared.Hash)); !env.OK {
		t.Fatalf("blob upload failed: %s", rec.Body.String())
	}
	// An unknown bundle must be rejected before touching the blob store.
	if rec := put(hash, content, "deadbeef"); rec.Code != http.StatusGone {
		t.Fatalf("unprepared bundle status = %d, want 410", rec.Code)
	}

	// Now the bundle is committed by deploy, and the site URL is stamped.
	rec = do(t, srv, http.MethodPost, "/app1/manage/deploy", "app1:s3cret", map[string]any{
		"static": map[string]any{"hash": prepared.Hash},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("static deploy status = %d body=%s", rec.Code, rec.Body.String())
	}
	var deployed struct {
		Static *StaticSite `json:"static"`
	}
	if err := json.Unmarshal(decodeEnvelope(t, rec).Result, &deployed); err != nil {
		t.Fatalf("decode deploy: %v", err)
	}
	if deployed.Static == nil || deployed.Static.URL != "https://example.test/app/app1/" {
		t.Fatalf("static site = %+v, want url https://example.test/app/app1/", deployed.Static)
	}

	// Re-preparing now that the blob is stored reports nothing missing.
	rec = do(t, srv, http.MethodPost, "/app1/manage/static/prepare", "app1:s3cret", map[string]any{
		"manifest": map[string]any{"/index.html": map[string]any{"hash": hash, "size": len(content)}},
		"config":   map[string]any{"spa": true},
	})
	var prepared2 StaticPrepare
	if err := json.Unmarshal(decodeEnvelope(t, rec).Result, &prepared2); err != nil {
		t.Fatalf("decode prepare 2: %v", err)
	}
	if len(prepared2.Missing) != 0 {
		t.Fatalf("missing = %v, want none", prepared2.Missing)
	}
}

func TestUnknownActionIsNotFound(t *testing.T) {
	srv := newTestServer(t)
	if rec := do(t, srv, http.MethodGet, "/app1/manage/nope", "app1:s3cret", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestValidateModuleNameAndParseToken(t *testing.T) {
	for _, name := range []string{"schema", "lib/cart", "lib/internal/fmt", "handlers/message", "endpoints/getProfile"} {
		if !ValidateModuleName(name) {
			t.Errorf("%q should be valid", name)
		}
	}
	for _, name := range []string{"", "handlers/a/b", "handlers", "lib", "other/x", "../escape", "handlers/../x", "handlers/a.json"} {
		if ValidateModuleName(name) {
			t.Errorf("%q should be invalid", name)
		}
	}
	if appID, secret, ok := ParseToken("app12:s3cret-key"); !ok || appID != "app12" || secret != "s3cret-key" {
		t.Fatalf("parse = %q %q %v", appID, secret, ok)
	}
	for _, token := range []string{"", "app:s", "app1:", "1:secret", "app1:has space", "app1:with:colon"} {
		if _, _, ok := ParseToken(token); ok {
			t.Errorf("%q should be invalid", token)
		}
	}
}
