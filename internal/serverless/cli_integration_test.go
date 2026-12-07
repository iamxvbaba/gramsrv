package serverless

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestOfficialCLIEndToEnd drives the real @tgcloud/cli against this management
// API, proving wire compatibility. It is opt-in: set TELESRV_TGCLOUD_CLI to the
// CLI's bin/tgcloud.js and ensure Node.js is on PATH.
func TestOfficialCLIEndToEnd(t *testing.T) {
	cli := os.Getenv("TELESRV_TGCLOUD_CLI")
	if cli == "" {
		t.Skip("set TELESRV_TGCLOUD_CLI to @tgcloud/cli bin/tgcloud.js to run this end-to-end test")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skipf("node not found on PATH: %v", err)
	}

	store := NewMemoryStore()
	if _, err := store.RegisterToken("app1:s3cret", 42); err != nil {
		t.Fatalf("register token: %v", err)
	}
	srv, err := NewServer(Config{Store: store, PublicBaseURL: "https://example.test"})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	ts := httptest.NewServer(prefixForTest("/serverless", srv))
	defer ts.Close()

	project := t.TempDir()
	writeTestProject(t, project)

	env := append(os.Environ(),
		"TG_CLOUD_API_URL="+ts.URL+"/serverless",
		"TGCLOUD_TOKEN=app1:s3cret",
		"TGCLOUD_ASSUME_TTY=0",
	)
	run := func(args ...string) string {
		cmd := exec.Command(node, append([]string{cli}, args...)...)
		cmd.Dir = project
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("tgcloud %s failed: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}

	if out := run("push", "--force"); !strings.Contains(out, "Done in") {
		t.Fatalf("push did not complete:\n%s", out)
	}
	// The deploy must be visible to a read-back.
	snapshot, err := store.Snapshot(t.Context(), "app1")
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if snapshot.Revision != 1 || snapshot.CanonicalModules["handlers/message"] == "" {
		t.Fatalf("unexpected snapshot after push: %+v", snapshot)
	}

	if out := run("run", "handlers/message", `{ chat: { id: 1 }, text: "hi" }`); !strings.Contains(out, "stub") {
		t.Fatalf("run output did not reach the engine:\n%s", out)
	}

	if out := run("status"); !strings.Contains(out, "in sync") && !strings.Contains(out, "No changes") {
		// status wording is CLI-version dependent; only assert it succeeds.
		_ = out
	}
}

func prefixForTest(base string, serverless http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != base && !strings.HasPrefix(r.URL.Path, base+"/") {
			http.NotFound(w, r)
			return
		}
		clone := r.Clone(r.Context())
		clone.URL.Path = strings.TrimPrefix(r.URL.Path, base)
		if clone.URL.Path == "" {
			clone.URL.Path = "/"
		}
		serverless.ServeHTTP(w, clone)
	})
}

func writeTestProject(t *testing.T, dir string) {
	t.Helper()
	files := map[string]string{
		"tgcloud/schema.js":           "import { table, integer } from 'sdk/db';\n\nexport const counters = table('counters', {\n  chatId: integer('chat_id').primaryKey(),\n});\n",
		"tgcloud/handlers/message.js": "import { api } from 'sdk';\n\nexport default async function (message) {\n  await api.sendMessage({ chat_id: message.chat.id, text: 'hi' });\n}\n",
	}
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
}
