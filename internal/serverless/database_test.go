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

	// The platform runs with foreign keys off: an unsatisfied reference must
	// be accepted by the connection setup applied from the DSN.
	dbExec(t, db, app, "run", "CREATE TABLE parent (id INTEGER PRIMARY KEY)")
	dbExec(t, db, app, "run", "CREATE TABLE child (pid INTEGER REFERENCES parent(id))")
	dbExec(t, db, app, "run", "INSERT INTO child (pid) VALUES (999)")
}

func TestDatabaseAllowsQueryFormPragmas(t *testing.T) {
	db := NewDatabase("")
	defer db.Close()
	app := App{ID: "app1"}
	for _, pragma := range []string{
		"PRAGMA journal_mode",
		"PRAGMA busy_timeout",
		"PRAGMA user_version",
		"PRAGMA database_list",
	} {
		_ = dbExec(t, db, app, "all", pragma)
	}
}

func TestDatabaseLineCommentEndsOnlyAtLF(t *testing.T) {
	db := NewDatabase(t.TempDir())
	defer db.Close()
	app := App{ID: "app1"}
	ctx := context.Background()
	payloadSQL := "-- x\rCREATE TRIGGER tr AFTER INSERT ON t BEGIN SELECT 1;\n" +
		"CREATE TABLE z (v TEXT); INSERT INTO z VALUES ('a');"
	payload, _ := json.Marshal(dbRequest{Mode: "run", SQL: payloadSQL})
	if _, err := db.Execute(ctx, app, payload); err == nil {
		t.Fatal("comment-CR trigger desync payload was accepted")
	}
	var rows []map[string]any
	if err := json.Unmarshal(dbExec(t, db, app, "all", "SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'z'"), &rows); err != nil {
		t.Fatalf("decode sqlite_master: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("multi-statement payload executed DDL: %#v", rows)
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
		// SQLite accepts whitespace/comments between PRAGMA tokens.
		"PRAGMA main . cache_size = 17",
		"PRAGMA cache_size/*x*/= 23",
		"PRAGMA cache_size -- comment\n = 23",
		"PRAGMA hard_heap_limit = 1",
		"PRAGMA soft_heap_limit = 1",
		"PRAGMA cache_size = ''",
		"PRAGMA foreign_keys = ON",
		"PRAGMA main . journal_mode ( WAL )",
		"PRAGMA table_info = 1",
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
	for _, pragma := range []string{
		"PRAGMA writable_schema=ON",
		"PRAGMA cache_size=23",
		"PRAGMA main . cache_size = 17",
		"PRAGMA cache_size/*x*/= 23",
		"PRAGMA cache_size=''",
		"PRAGMA hard_heap_limit=1",
		"PRAGMA soft_heap_limit=1",
		"PRAGMA foreign_keys",
		"PRAGMA foreign_keys=ON",
	} {
		if _, err := raw.ExecContext(ctx, pragma); err == nil {
			t.Fatalf("authorizer allowed %s", pragma)
		}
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

func TestDatabaseTriggerParserDoesNotCountKeywordIdentifiers(t *testing.T) {
	db := NewDatabase(t.TempDir())
	defer db.Close()
	ctx := context.Background()
	app := App{ID: "app1"}
	dbExec(t, db, app, "run", "CREATE TABLE t (id INTEGER PRIMARY KEY, begin INTEGER NOT NULL DEFAULT 0, end INTEGER NOT NULL DEFAULT 0)")

	// Keyword-valued column names and CASE ... END inside a trigger body must
	// not confuse the statement splitter or hide a following statement.
	rejected := []string{
		`CREATE TRIGGER tr AFTER UPDATE ON t BEGIN
  UPDATE t SET begin = new.begin + 1;
END;
PRAGMA cache_size = 31;`,
		`CREATE TRIGGER tr AFTER UPDATE ON t BEGIN
  UPDATE t SET begin = CASE WHEN new.begin > 0 THEN 1 ELSE 2 END;
END;
SELECT 2;`,
		`CREATE TRIGGER tr AFTER INSERT ON t BEGIN
  UPDATE t SET end = 1;
END;
CREATE TABLE hidden (v TEXT);`,
	}
	for _, statement := range rejected {
		payload, _ := json.Marshal(dbRequest{Mode: "run", SQL: statement})
		if _, err := db.Execute(ctx, app, payload); err == nil {
			t.Fatalf("multi-statement trigger payload was accepted: %q", statement)
		}
	}

	dbExec(t, db, app, "run", `CREATE TRIGGER tr_ok AFTER UPDATE ON t
BEGIN
  UPDATE t SET begin = new.begin + 1, end = CASE WHEN new.begin > 0 THEN 2 ELSE 3 END WHERE id = new.id;
END`)
	dbExec(t, db, app, "run", "INSERT INTO t (id, begin) VALUES (1, 0)")
	dbExec(t, db, app, "run", "UPDATE t SET id = 1 WHERE id = 1")
	var got map[string]any
	if err := json.Unmarshal(dbExec(t, db, app, "get", "SELECT begin, end FROM t WHERE id = 1"), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got["begin"] != float64(1) || got["end"] != float64(3) {
		t.Fatalf("trigger with keyword identifiers result = %#v", got)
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
