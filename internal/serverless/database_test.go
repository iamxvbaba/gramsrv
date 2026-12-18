package serverless

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
)

func dbExec(t *testing.T, db *Database, app App, mode, sqlText string, params ...any) json.RawMessage {
	t.Helper()
	payload, err := json.Marshal(dbRequest{Mode: mode, SQL: sqlText, Params: params})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	out, err := db.Execute(context.Background(), app, payload)
	if err != nil {
		t.Fatalf("execute %s %q: %v", mode, sqlText, err)
	}
	return out
}

func TestDatabaseExecuteModes(t *testing.T) {
	db := NewDatabase("")
	defer db.Close()
	app := App{ID: "app1"}

	dbExec(t, db, app, "run", "CREATE TABLE counters (chat_id INTEGER PRIMARY KEY, seen INTEGER NOT NULL DEFAULT 0)")

	var runResult struct {
		RowsAffected    int64 `json:"rowsAffected"`
		LastInsertRowid int64 `json:"lastInsertRowid"`
	}
	if err := json.Unmarshal(dbExec(t, db, app, "run", "INSERT INTO counters (chat_id, seen) VALUES (?, ?)", 1, 5), &runResult); err != nil {
		t.Fatalf("decode run: %v", err)
	}
	if runResult.RowsAffected != 1 || runResult.LastInsertRowid != 1 {
		t.Fatalf("run result = %+v", runResult)
	}

	var all []map[string]any
	if err := json.Unmarshal(dbExec(t, db, app, "all", "SELECT chat_id, seen FROM counters"), &all); err != nil {
		t.Fatalf("decode all: %v", err)
	}
	if len(all) != 1 || all[0]["seen"] != float64(5) {
		t.Fatalf("all = %#v", all)
	}

	var got map[string]any
	if err := json.Unmarshal(dbExec(t, db, app, "get", "SELECT seen FROM counters WHERE chat_id = ?", 1), &got); err != nil {
		t.Fatalf("decode get: %v", err)
	}
	if got["seen"] != float64(5) {
		t.Fatalf("get = %#v", got)
	}

	var values [][]any
	if err := json.Unmarshal(dbExec(t, db, app, "values", "SELECT chat_id, seen FROM counters"), &values); err != nil {
		t.Fatalf("decode values: %v", err)
	}
	if len(values) != 1 || len(values[0]) != 2 || values[0][0] != float64(1) || values[0][1] != float64(5) {
		t.Fatalf("values = %#v", values)
	}

	// UPDATE and DELETE report affected rows.
	var updated struct {
		RowsAffected int64 `json:"rowsAffected"`
	}
	if err := json.Unmarshal(dbExec(t, db, app, "run", "UPDATE counters SET seen = seen + 1 WHERE chat_id = ?", 1), &updated); err != nil {
		t.Fatalf("decode update: %v", err)
	}
	if updated.RowsAffected != 1 {
		t.Fatalf("updated = %+v", updated)
	}
}

func TestDatabaseReturningAndGetMissAndForeignKeyOff(t *testing.T) {
	db := NewDatabase("")
	defer db.Close()
	app := App{ID: "app1"}
	dbExec(t, db, app, "run", "CREATE TABLE counters (chat_id INTEGER PRIMARY KEY, seen INTEGER NOT NULL)")

	var returning struct {
		RowsAffected int64            `json:"rowsAffected"`
		Rows         []map[string]any `json:"rows"`
	}
	if err := json.Unmarshal(dbExec(t, db, app, "run",
		"INSERT INTO counters (chat_id, seen) VALUES (?, ?) RETURNING chat_id, seen", 7, 3), &returning); err != nil {
		t.Fatalf("decode returning: %v", err)
	}
	if returning.RowsAffected != 1 || len(returning.Rows) != 1 || returning.Rows[0]["seen"] != float64(3) {
		t.Fatalf("returning = %+v", returning)
	}

	if got := string(dbExec(t, db, app, "get", "SELECT seen FROM counters WHERE chat_id = ?", 999)); got != "null" {
		t.Fatalf("missing get = %s, want null", got)
	}

	// The platform runs with foreign keys off.
	row := dbExec(t, db, app, "get", "PRAGMA foreign_keys")
	var pragma map[string]any
	if err := json.Unmarshal(row, &pragma); err != nil {
		t.Fatalf("decode pragma: %v", err)
	}
	if pragma["foreign_keys"] != float64(0) {
		t.Fatalf("foreign_keys = %#v, want 0", pragma["foreign_keys"])
	}
}

func TestDatabaseDeniesAttachAcrossApps(t *testing.T) {
	dir := t.TempDir()
	db := NewDatabase(dir)
	defer db.Close()
	ctx := context.Background()
	app1 := App{ID: "app1"}
	app2 := App{ID: "app2"}

	dbExec(t, db, app1, "run", "CREATE TABLE secret (v TEXT)")
	dbExec(t, db, app1, "run", "INSERT INTO secret (v) VALUES (?)", "classified")

	// app2 must not be able to ATTACH app1's database file and read it.
	payload, err := json.Marshal(dbRequest{
		Mode: "all",
		SQL:  "ATTACH DATABASE '" + filepath.Join(dir, "app1.sqlite") + "' AS other",
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if _, err := db.Execute(ctx, app2, payload); err == nil {
		t.Fatal("ATTACH to another app's database must be denied")
	}
}

func TestDatabaseRejectsVacuumInto(t *testing.T) {
	db := NewDatabase(t.TempDir())
	defer db.Close()
	ctx := context.Background()
	app := App{ID: "app1"}
	dbExec(t, db, app, "run", "CREATE TABLE secret (v TEXT)")

	for _, statement := range []string{
		"VACUUM INTO '" + filepath.Join(t.TempDir(), "escape.sqlite") + "'",
		"-- comment\nVACUUM INTO '/tmp/escape.sqlite'",
		"ATTACH DATABASE '/tmp/escape.sqlite' AS other",
	} {
		payload, err := json.Marshal(dbRequest{Mode: "run", SQL: statement})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if _, err := db.Execute(ctx, app, payload); err == nil {
			t.Fatalf("forbidden statement %q was accepted", statement)
		}
	}
}

func TestDatabaseRejectsMultiStatementAndDangerousPragmas(t *testing.T) {
	db := NewDatabase(t.TempDir())
	defer db.Close()
	ctx := context.Background()
	app := App{ID: "app1"}
	dbExec(t, db, app, "run", "CREATE TABLE secret (v TEXT)")

	for _, statement := range []string{
		"SELECT 1; VACUUM INTO '/tmp/escape.sqlite'",
		"; VACUUM INTO '/tmp/escape.sqlite'",
		"SELECT 1; SELECT 2",
		"PRAGMA writable_schema = ON",
		"PRAGMA temp_store_directory = '/tmp'",
		"PRAGMA main.writable_schema = ON",
		"PRAGMA journal_mode(WAL)",
	} {
		payload, err := json.Marshal(dbRequest{Mode: "run", SQL: statement})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if _, err := db.Execute(ctx, app, payload); err == nil {
			t.Fatalf("forbidden statement %q was accepted", statement)
		}
	}

	// Semicolons inside literals and read-only introspection pragmas remain valid.
	if got := string(dbExec(t, db, app, "get", "SELECT ';' AS marker")); got != `{"marker":";"}` {
		t.Fatalf("string literal with semicolon = %s", got)
	}
	if got := string(dbExec(t, db, app, "all", "PRAGMA table_info(secret)")); got == "" || got == "null" {
		t.Fatalf("table_info returned %q", got)
	}

	// The connection authorizer is defense in depth: bypassing the SQL filter
	// and issuing a forbidden pragma/function on the underlying connection is
	// still denied.
	raw, err := db.open(app.ID)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := raw.ExecContext(ctx, "PRAGMA writable_schema=ON"); err == nil {
		t.Fatal("authorizer allowed PRAGMA writable_schema=ON")
	}
	if _, err := raw.ExecContext(ctx, "SELECT load_extension('x')"); err == nil {
		t.Fatal("authorizer allowed load_extension")
	}
}

func TestDatabaseAllowsSingleCreateTriggerWithInternalSemicolons(t *testing.T) {
	db := NewDatabase("")
	defer db.Close()
	app := App{ID: "app1"}
	dbExec(t, db, app, "run", "CREATE TABLE items (id INTEGER PRIMARY KEY, touched INTEGER NOT NULL DEFAULT 0)")
	dbExec(t, db, app, "run", "CREATE TABLE audit (item_id INTEGER NOT NULL)")
	dbExec(t, db, app, "run", `CREATE TRIGGER items_touch AFTER UPDATE ON items
BEGIN
  UPDATE items SET touched = new.touched + 1 WHERE id = new.id;
  INSERT INTO audit (item_id) VALUES (new.id);
END`)
	dbExec(t, db, app, "run", "INSERT INTO items (id) VALUES (1)")
	dbExec(t, db, app, "run", "UPDATE items SET touched = 1 WHERE id = 1")
	var got map[string]any
	if err := json.Unmarshal(dbExec(t, db, app, "get", "SELECT touched FROM items WHERE id = 1"), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got["touched"] != float64(2) {
		t.Fatalf("touched = %#v, want trigger to increment to 2", got["touched"])
	}
	var audit []map[string]any
	if err := json.Unmarshal(dbExec(t, db, app, "all", "SELECT item_id FROM audit"), &audit); err != nil {
		t.Fatalf("decode audit: %v", err)
	}
	if len(audit) != 1 || audit[0]["item_id"] != float64(1) {
		t.Fatalf("audit = %#v", audit)
	}
	// A second top-level statement after the trigger is still rejected.
	payload, _ := json.Marshal(dbRequest{Mode: "run", SQL: "CREATE TRIGGER x AFTER UPDATE ON items BEGIN SELECT 1; END; SELECT 2"})
	if _, err := db.Execute(context.Background(), app, payload); err == nil {
		t.Fatal("multiple statements around CREATE TRIGGER were accepted")
	}
}

func TestDatabaseNormalizesBoolParams(t *testing.T) {
	db := NewDatabase("")
	defer db.Close()
	app := App{ID: "app1"}
	dbExec(t, db, app, "run", "CREATE TABLE flags (id INTEGER PRIMARY KEY, on_off INTEGER)")
	dbExec(t, db, app, "run", "INSERT INTO flags (id, on_off) VALUES (?, ?)", 1, true)
	var got map[string]any
	if err := json.Unmarshal(dbExec(t, db, app, "get", "SELECT on_off FROM flags WHERE id = 1"), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got["on_off"] != float64(1) {
		t.Fatalf("on_off = %#v, want 1", got["on_off"])
	}
}
