package serverless

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func deployStaticSite(t *testing.T, store *MemoryStore, appID string, files map[string]string, config string) {
	t.Helper()
	ctx := context.Background()
	manifest := make(map[string]StaticFile, len(files))
	blobs := make(map[string][]byte, len(files))
	for path, content := range files {
		sum := sha256.Sum256([]byte(content))
		hash := hex.EncodeToString(sum[:])
		manifest[path] = StaticFile{Hash: hash, Size: int64(len(content))}
		blobs[hash] = []byte(content)
	}
	prepared, err := store.PrepareStatic(ctx, appID, manifest, json.RawMessage(config))
	if err != nil {
		t.Fatalf("PrepareStatic: %v", err)
	}
	for hash, data := range blobs {
		if err := store.PutBlob(ctx, appID, hash, prepared.Hash, data); err != nil {
			t.Fatalf("PutBlob %s: %v", hash, err)
		}
	}
	if _, err := store.Deploy(ctx, appID, DeployInput{Static: &StaticRequest{Hash: prepared.Hash}}); err != nil {
		t.Fatalf("Deploy static: %v", err)
	}
}

func TestStaticServerServesDeployedSite(t *testing.T) {
	store := NewMemoryStore()
	if _, err := store.RegisterToken("app1:s3cret", 1); err != nil {
		t.Fatalf("register: %v", err)
	}
	deployStaticSite(t, store, "app1", map[string]string{
		"index.html":    "<html>home</html>",
		"assets/app.js": "console.log('app')",
	}, `{"spa":true,"immutable":["/assets/*"],"headers":[{"path":"/*","set":{"Referrer-Policy":"no-referrer"}}],"redirects":[{"from":"/old","to":"/new","status":301}]}`)

	handler := NewStaticServer(store, nil)
	get := func(target string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		return rec
	}

	if rec := get("/app1/"); rec.Code != http.StatusOK || rec.Body.String() != "<html>home</html>" {
		t.Fatalf("index: code=%d body=%q", rec.Code, rec.Body.String())
	}
	if rec := get("/app1/assets/app.js"); rec.Code != http.StatusOK ||
		rec.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("asset: code=%d cache=%q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	// SPA fallback for a path with no extension.
	if rec := get("/app1/some/route"); rec.Code != http.StatusOK || rec.Body.String() != "<html>home</html>" {
		t.Fatalf("spa fallback: code=%d body=%q", rec.Code, rec.Body.String())
	}
	// A path with an extension still 404s under SPA.
	if rec := get("/app1/missing.js"); rec.Code != http.StatusNotFound {
		t.Fatalf("missing asset: code=%d, want 404", rec.Code)
	}
	// Redirect rule wins before file lookup.
	rec := get("/app1/old")
	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "/new" {
		t.Fatalf("redirect: code=%d location=%q", rec.Code, rec.Header().Get("Location"))
	}
	// Header rule applied to the index.
	if rec := get("/app1/"); rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("header rule not applied: %q", rec.Header().Get("Referrer-Policy"))
	}
	// Unknown app is a 404.
	if rec := get("/app999/"); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown app: code=%d", rec.Code)
	}
}

func TestStaticURLStampedWithSiteBasePath(t *testing.T) {
	server, err := NewServer(Config{
		Store:         NewMemoryStore(),
		PublicBaseURL: "https://example.test",
		SiteBasePath:  "/app",
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	site := server.siteWithURL("app1", &StaticSite{Hash: "abc"})
	if site.URL != "https://example.test/app/app1/" {
		t.Fatalf("site URL = %q", site.URL)
	}
}
