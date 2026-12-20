package serverless

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func TestSchemaChangesAndApply(t *testing.T) {
	db := NewDatabase("")
	defer db.Close()
	ctx := context.Background()
	app := App{ID: "app1"}

	desired := SchemaDescriptor{Tables: []SchemaTable{{
		Name: "counters",
		Columns: []SchemaColumn{
			{Name: "chat_id", Type: "INTEGER", PrimaryKey: true},
			{Name: "seen", Type: "INTEGER", NotNull: true, Default: json.RawMessage("0")},
		},
	}}}

	changes, err := db.SchemaChanges(ctx, app, desired)
	if err != nil {
		t.Fatalf("SchemaChanges: %v", err)
	}
	if len(changes) != 1 || changes[0].Kind != "create_table" || changes[0].Status != "safe" {
		t.Fatalf("changes = %+v, want one safe create_table", changes)
	}

	if applied, err := db.ApplyChanges(ctx, app, changes, nil); err != nil || applied != 1 {
		t.Fatalf("ApplyChanges = %d, %v", applied, err)
	}
	if remaining, err := db.SchemaChanges(ctx, app, desired); err != nil || len(remaining) != 0 {
		t.Fatalf("re-diff after apply = %+v, %v (want empty)", remaining, err)
	}

	// A new declared column is a safe create_column.
	desired.Tables[0].Columns = append(desired.Tables[0].Columns, SchemaColumn{Name: "note", Type: "TEXT"})
	changes, _ = db.SchemaChanges(ctx, app, desired)
	if len(changes) != 1 || changes[0].Kind != "create_column" || changes[0].Column != "note" {
		t.Fatalf("create_column changes = %+v", changes)
	}
	if _, err := db.ApplyChanges(ctx, app, changes, nil); err != nil {
		t.Fatalf("apply create_column: %v", err)
	}
	if remaining, _ := db.SchemaChanges(ctx, app, desired); len(remaining) != 0 {
		t.Fatalf("remaining = %+v, want empty", remaining)
	}

	// A type change is manual, not auto-applied.
	desired.Tables[0].Columns[1].Type = "TEXT"
	changes, _ = db.SchemaChanges(ctx, app, desired)
	if len(changes) != 1 || changes[0].Kind != "change_column" || changes[0].Status != "manual" {
		t.Fatalf("change_column changes = %+v", changes)
	}
	if applied, _ := db.ApplyChanges(ctx, app, changes, nil); applied != 0 {
		t.Fatalf("manual change should not auto-apply, applied = %d", applied)
	}
}

func TestSchemaRejectsUnsafeDDLAndDefaults(t *testing.T) {
	db := NewDatabase("")
	defer db.Close()
	ctx := context.Background()
	app := App{ID: "app1"}

	maliciousType := SchemaDescriptor{Tables: []SchemaTable{{
		Name: "counters",
		Columns: []SchemaColumn{{
			Name: "x",
			Type: "TEXT DEFAULT 1); VACUUM INTO '/tmp/other.sqlite'; --",
		}},
	}}}
	if _, err := db.SchemaChanges(ctx, app, maliciousType); err == nil {
		t.Fatal("unsafe column type was accepted")
	}

	maliciousDefault := SchemaDescriptor{Tables: []SchemaTable{{
		Name: "counters",
		Columns: []SchemaColumn{{
			Name:    "x",
			Type:    "TEXT",
			Default: json.RawMessage(`{"sql":"1); VACUUM INTO '/tmp/other.sqlite'; --"}`),
		}},
	}}}
	if _, err := db.SchemaChanges(ctx, app, maliciousDefault); err == nil {
		t.Fatal("unsafe SQL default was accepted")
	}

	changes := []DBChange{{
		Kind: "create_table", Table: "evil", Status: "safe",
		SQL: "CREATE TABLE evil (x TEXT); VACUUM INTO '/tmp/other.sqlite';",
	}}
	if applied, err := db.ApplyChanges(ctx, app, changes, nil); err == nil || applied != 0 {
		t.Fatalf("ApplyChanges malicious SQL = applied=%d err=%v, want 0/error", applied, err)
	}
}

func TestSchemaDeprecatedDropsAreWarnings(t *testing.T) {
	db := NewDatabase("")
	defer db.Close()
	ctx := context.Background()
	app := App{ID: "app1"}

	base := SchemaDescriptor{Tables: []SchemaTable{{
		Name: "counters",
		Columns: []SchemaColumn{
			{Name: "id", Type: "INTEGER", PrimaryKey: true},
			{Name: "email", Type: "TEXT"},
		},
	}}}
	changes, _ := db.SchemaChanges(ctx, app, base)
	if _, err := db.ApplyChanges(ctx, app, changes, nil); err != nil {
		t.Fatalf("seed apply: %v", err)
	}

	deprecated := base
	deprecated.Tables[0].Columns[1].Deprecated = true
	changes, _ = db.SchemaChanges(ctx, app, deprecated)
	if len(changes) != 1 || changes[0].Kind != "drop_column" || changes[0].Status != "warning" {
		t.Fatalf("deprecated column changes = %+v, want one warning drop_column", changes)
	}

	dropTable := SchemaDescriptor{Tables: []SchemaTable{{Name: "counters", Deprecated: true}}}
	changes, _ = db.SchemaChanges(ctx, app, dropTable)
	if len(changes) != 1 || changes[0].Kind != "drop_table" || changes[0].Status != "warning" {
		t.Fatalf("deprecated table changes = %+v, want one warning drop_table", changes)
	}
}

// fakeSchemaEngine supplies a fixed schema for the management-layer test.
type fakeSchemaEngine struct{ desc SchemaDescriptor }

func (fakeSchemaEngine) Run(context.Context, App, string, map[string]string, any, any) (RunResult, error) {
	return RunResult{}, nil
}

func (f fakeSchemaEngine) Schema(context.Context, App, map[string]string) (SchemaDescriptor, error) {
	return f.desc, nil
}

func TestDeployComputesAndMigrateAppliesSchema(t *testing.T) {
	store := NewMemoryStore()
	if _, err := store.RegisterToken("app1:s3cret", 42); err != nil {
		t.Fatalf("register: %v", err)
	}
	db := NewDatabase("")
	defer db.Close()
	desc := SchemaDescriptor{Tables: []SchemaTable{{
		Name:    "counters",
		Columns: []SchemaColumn{{Name: "chat_id", Type: "INTEGER", PrimaryKey: true}},
	}}}
	srv, err := NewServer(Config{Store: store, Engine: fakeSchemaEngine{desc: desc}, Database: db, PublicBaseURL: "https://example.test"})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	rec := do(t, srv, http.MethodPost, "/app1/manage/deploy", "app1:s3cret", map[string]any{
		"manifest":        []string{"schema", "handlers/message"},
		"changed_sources": map[string]string{"schema": "export const x = 1", "handlers/message": "code"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("deploy status = %d body=%s", rec.Code, rec.Body.String())
	}
	var deployed struct {
		DBChanges []DBChange `json:"db_changes"`
	}
	if err := json.Unmarshal(decodeEnvelope(t, rec).Result, &deployed); err != nil {
		t.Fatalf("decode deploy: %v", err)
	}
	if len(deployed.DBChanges) != 1 || deployed.DBChanges[0].Kind != "create_table" {
		t.Fatalf("deploy db_changes = %+v", deployed.DBChanges)
	}

	// GET /migrate reports the pending change.
	rec = do(t, srv, http.MethodGet, "/app1/manage/migrate", "app1:s3cret", nil)
	var pending struct {
		DBChanges []DBChange `json:"db_changes"`
	}
	if err := json.Unmarshal(decodeEnvelope(t, rec).Result, &pending); err != nil {
		t.Fatalf("decode migrate: %v", err)
	}
	if len(pending.DBChanges) != 1 {
		t.Fatalf("pending = %+v", pending.DBChanges)
	}

	// Apply it by id; the next read is empty.
	rec = do(t, srv, http.MethodPost, "/app1/manage/migrate", "app1:s3cret", map[string]any{
		"apply": []string{pending.DBChanges[0].ID()},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("apply status = %d body=%s", rec.Code, rec.Body.String())
	}
	var after struct {
		DBChanges []DBChange `json:"db_changes"`
	}
	if err := json.Unmarshal(decodeEnvelope(t, rec).Result, &after); err != nil {
		t.Fatalf("decode apply: %v", err)
	}
	if len(after.DBChanges) != 0 {
		t.Fatalf("after apply db_changes = %+v, want empty", after.DBChanges)
	}
}
