package serverless

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// fakeAPICaller answers Bot API calls for runtime tests with an ok envelope.
type fakeAPICaller struct{}

func (fakeAPICaller) Call(_ context.Context, _ App, method string, _ json.RawMessage) (json.RawMessage, error) {
	return json.RawMessage(`{"ok":true,"result":{"message_id":99,"method":"` + method + `"}}`), nil
}

func newNodeEngineWithHost(t *testing.T, host Host) *NodeEngine {
	return newNodeEngineWithHostTimeout(t, host, 20*time.Second)
}

func newNodeEngineWithHostTimeout(t *testing.T, host Host, timeout time.Duration) *NodeEngine {
	t.Helper()
	root := os.Getenv("TELESRV_SERVERLESS_RUNTIME_ROOT")
	if root == "" {
		t.Skip("set TELESRV_SERVERLESS_RUNTIME_ROOT to a directory whose node_modules has isolated-vm")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skipf("node not found on PATH: %v", err)
	}
	engine, err := NewNodeEngine(NodeEngineConfig{
		NodePath:    os.Getenv("TELESRV_SERVERLESS_NODE_PATH"),
		RuntimeRoot: root,
		Host:        host,
		Timeout:     timeout,
	})
	if err != nil {
		t.Fatalf("NewNodeEngine: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	return engine
}

func newNodeEngineForTest(t *testing.T) *NodeEngine {
	t.Helper()
	db := NewDatabase("")
	t.Cleanup(func() { _ = db.Close() })
	return newNodeEngineWithHost(t, &RuntimeHost{DB: db, API: fakeAPICaller{}})
}

func TestNodeEngineRunsHandlerWithSdkAndConsole(t *testing.T) {
	engine := newNodeEngineForTest(t)
	sources := map[string]string{
		"handlers/message": "import { api } from 'sdk';\n" +
			"import { greet } from '../lib/greet.js';\n" +
			"export default async function (message) {\n" +
			"  console.log('incoming', message.text);\n" +
			"  const sent = await api.sendMessage({ chat_id: message.chat.id, text: greet(message.text) });\n" +
			"  return { sent, echoed: greet(message.text) };\n" +
			"}\n",
		"lib/greet": "export function greet(text) { return 'hi ' + text; }\n",
	}
	result, err := engine.Run(context.Background(), App{ID: "app1"}, "handlers/message", sources,
		map[string]any{"chat": map[string]any{"id": 1}, "text": "ann"}, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(result.Log) != 1 || result.Log[0].Message != "incoming ann" {
		t.Fatalf("logs = %+v, want one 'incoming ann'", result.Log)
	}
	value, ok := result.Result.(map[string]any)
	if !ok {
		t.Fatalf("result = %#v", result.Result)
	}
	if value["echoed"] != "hi ann" {
		t.Fatalf("echoed = %#v", value["echoed"])
	}
	sent, ok := value["sent"].(map[string]any)
	if !ok || sent["method"] != "sendMessage" || sent["message_id"] != float64(99) {
		t.Fatalf("api bridge = %#v", value["sent"])
	}
}

func TestNodeEngineRunsHandlerWithDatabase(t *testing.T) {
	engine := newNodeEngineForTest(t)
	sources := map[string]string{
		"schema": "import { table, integer } from 'sdk/db';\n" +
			"export const counters = table('counters', {\n" +
			"  chatId: integer('chat_id').primaryKey(),\n" +
			"  seen: integer('seen').notNull().default(0),\n" +
			"});\n",
		"handlers/message": "import { db } from 'sdk';\n" +
			"import { sql } from 'sdk/db';\n" +
			"import { counters } from '../schema.js';\n" +
			"export default async function (message) {\n" +
			"  await db.run('CREATE TABLE IF NOT EXISTS counters (chat_id INTEGER PRIMARY KEY, seen INTEGER NOT NULL DEFAULT 0)');\n" +
			"  const result = await db.insert(counters).values({ chatId: message.chat.id, seen: 1 })\n" +
			"    .onConflictDoUpdate({ target: counters.chatId, set: { seen: sql`${counters.seen} + 1` } })\n" +
			"    .returning().run();\n" +
			"  const [row] = result.rows;\n" +
			"  const count = await db.$count(counters);\n" +
			"  return { seen: row.seen, count };\n" +
			"}\n",
	}
	runOnce := func() map[string]any {
		t.Helper()
		result, err := engine.Run(context.Background(), App{ID: "app1"}, "handlers/message", sources,
			map[string]any{"chat": map[string]any{"id": 7}}, nil)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		value, ok := result.Result.(map[string]any)
		if !ok {
			t.Fatalf("result = %#v", result.Result)
		}
		return value
	}
	if got := runOnce()["seen"]; got != float64(1) {
		t.Fatalf("first seen = %#v, want 1", got)
	}
	second := runOnce()
	if second["seen"] != float64(2) {
		t.Fatalf("second seen = %#v, want 2 (upsert increments)", second["seen"])
	}
	if second["count"] != float64(1) {
		t.Fatalf("count = %#v, want 1", second["count"])
	}
}

func TestNodeEngineFetch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"value":42}`))
	}))
	defer server.Close()

	db := NewDatabase("")
	t.Cleanup(func() { _ = db.Close() })
	engine := newNodeEngineWithHost(t, &RuntimeHost{DB: db, API: fakeAPICaller{}, Client: server.Client()})

	sources := map[string]string{
		"handlers/message": "import { fetch } from 'sdk';\n" +
			"export default async function () {\n" +
			"  const res = await fetch('" + server.URL + "');\n" +
			"  const body = await res.json();\n" +
			"  return { ok: res.ok, status: res.status, value: body.value };\n" +
			"}\n",
	}
	result, err := engine.Run(context.Background(), App{ID: "app1"}, "handlers/message", sources, nil, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	value, ok := result.Result.(map[string]any)
	if !ok {
		t.Fatalf("result = %#v", result.Result)
	}
	if value["ok"] != true || value["status"] != float64(200) || value["value"] != float64(42) {
		t.Fatalf("fetch result = %#v", value)
	}
}

func TestNodeEngineSchemaEvaluation(t *testing.T) {
	engine := newNodeEngineForTest(t)
	sources := map[string]string{
		"schema": "import { table, integer, text } from 'sdk/db';\n" +
			"export const counters = table('counters', {\n" +
			"  chatId: integer('chat_id').primaryKey(),\n" +
			"  seen: integer('seen').notNull().default(0),\n" +
			"  note: text('note'),\n" +
			"});\n",
	}
	descriptor, err := engine.Schema(context.Background(), App{ID: "app1"}, sources)
	if err != nil {
		t.Fatalf("Schema: %v", err)
	}
	if len(descriptor.Tables) != 1 || descriptor.Tables[0].Name != "counters" {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	columns := descriptor.Tables[0].Columns
	if len(columns) != 3 {
		t.Fatalf("columns = %+v", columns)
	}
	if columns[0].Name != "chat_id" || !columns[0].PrimaryKey {
		t.Fatalf("chat_id column = %+v", columns[0])
	}
	if columns[1].Name != "seen" || !columns[1].NotNull || string(columns[1].Default) != "0" {
		t.Fatalf("seen column = %+v (default %s)", columns[1], columns[1].Default)
	}
	if columns[2].Type != "TEXT" {
		t.Fatalf("note column = %+v", columns[2])
	}
}

func TestNodeEngineTimeoutKillsRunawayHandler(t *testing.T) {
	db := NewDatabase("")
	t.Cleanup(func() { _ = db.Close() })
	engine := newNodeEngineWithHostTimeout(t, &RuntimeHost{DB: db, API: fakeAPICaller{}}, 800*time.Millisecond)

	start := time.Now()
	_, err := engine.Run(context.Background(), App{ID: "app1"}, "handlers/message", map[string]string{
		"handlers/message": "export default async function () { await new Promise(() => {}); }\n",
	}, nil, nil)
	if err == nil {
		t.Fatal("expected a timeout error for a never-resolving handler")
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("timeout took %v, want prompt cancellation", elapsed)
	}
}

func TestNodeEngineCapsConsoleOutput(t *testing.T) {
	engine := newNodeEngineForTest(t)
	sources := map[string]string{
		"handlers/message": "export default async function () {\n" +
			"  for (let i = 0; i < 5000; i++) console.log('line ' + i);\n" +
			"  return null;\n" +
			"}\n",
	}
	result, err := engine.Run(context.Background(), App{ID: "app1"}, "handlers/message", sources, nil, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(result.Log) > 202 {
		t.Fatalf("log entries = %d, want capped (~200)", len(result.Log))
	}
	last := result.Log[len(result.Log)-1]
	if last.Level != "wrn" || !strings.Contains(last.Message, "truncated") {
		t.Fatalf("last log = %+v, want a truncation marker", last)
	}
}

func TestNodeEngineSurfacesHandlerAndSqlErrors(t *testing.T) {
	engine := newNodeEngineForTest(t)

	_, err := engine.Run(context.Background(), App{ID: "app1"}, "handlers/message", map[string]string{
		"handlers/message": "export default async function () { throw new Error('boom'); }\n",
	}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("throw error = %v, want to contain boom", err)
	}

	_, err = engine.Run(context.Background(), App{ID: "app1"}, "handlers/message", map[string]string{
		"handlers/message": "import { db } from 'sdk';\nexport default async function () { return db.all('select * from does_not_exist'); }\n",
	}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "does_not_exist") {
		t.Fatalf("sql error = %v, want a no-such-table error", err)
	}
}
