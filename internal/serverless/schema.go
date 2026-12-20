package serverless

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// SchemaColumn is one declared column, produced by evaluating schema.js.
type SchemaColumn struct {
	Name          string          `json:"name"`
	Type          string          `json:"type"`
	NotNull       bool            `json:"notNull,omitempty"`
	PrimaryKey    bool            `json:"primaryKey,omitempty"`
	AutoIncrement bool            `json:"autoIncrement,omitempty"`
	Unique        bool            `json:"unique,omitempty"`
	Deprecated    bool            `json:"deprecated,omitempty"`
	Default       json.RawMessage `json:"default,omitempty"`
}

// SchemaTable is one declared table.
type SchemaTable struct {
	Name       string         `json:"name"`
	Columns    []SchemaColumn `json:"columns"`
	Deprecated bool           `json:"deprecated,omitempty"`
}

// SchemaDescriptor is the parsed schema.js: every declared table.
type SchemaDescriptor struct {
	Tables []SchemaTable `json:"tables"`
}

// DBChange is one pending schema change, shaped for the CLI's migrate walkthrough.
type DBChange struct {
	Kind        string        `json:"kind"`
	Table       string        `json:"table"`
	Column      string        `json:"column,omitempty"`
	Index       string        `json:"index,omitempty"`
	Status      string        `json:"status"`
	SQL         string        `json:"sql,omitempty"`
	Description string        `json:"description,omitempty"`
	Reason      string        `json:"reason,omitempty"`
	Action      string        `json:"action,omitempty"`
	Diff        *DBChangeDiff `json:"diff,omitempty"`
}

// DBChangeDiff is the current/expected pair shown for change_* kinds.
type DBChangeDiff struct {
	Current  string `json:"current"`
	Expected string `json:"expected"`
}

// ID is the deterministic change id the CLI uses to reference a change.
func (c DBChange) ID() string {
	if c.Column != "" {
		return c.Kind + ":" + c.Table + "." + c.Column
	}
	if c.Index != "" {
		return c.Kind + ":" + c.Table + "." + c.Index
	}
	return c.Kind + ":" + c.Table
}

// liveColumn is a column read from the live SQLite database.
type liveColumn struct {
	name    string
	typ     string
	notNull bool
}

// SchemaChanges diffs the declared schema against the live database.
func (d *Database) SchemaChanges(ctx context.Context, app App, desired SchemaDescriptor) ([]DBChange, error) {
	if err := validateSchemaDescriptor(desired); err != nil {
		return nil, err
	}
	db, err := d.open(app.ID)
	if err != nil {
		return nil, err
	}
	live, err := readLiveSchema(ctx, db)
	if err != nil {
		return nil, err
	}

	desiredTables := make(map[string]SchemaTable, len(desired.Tables))
	for _, table := range desired.Tables {
		desiredTables[table.Name] = table
	}

	var changes []DBChange
	for _, table := range desired.Tables {
		liveColumns, exists := live[table.Name]
		if !exists {
			if table.Deprecated {
				continue // a table that never existed has nothing to drop
			}
			changes = append(changes, DBChange{
				Kind: "create_table", Table: table.Name, Status: "safe",
				SQL: createTableSQL(table),
			})
			continue
		}
		if table.Deprecated {
			changes = append(changes, DBChange{
				Kind: "drop_table", Table: table.Name, Status: "warning",
				SQL:    fmt.Sprintf("DROP TABLE %s", quoteSQLIdent(table.Name)),
				Reason: "the table is marked deprecated",
			})
			continue
		}
		changes = append(changes, columnChanges(table, liveColumns)...)
	}

	// Tables present in the database but not declared are reported, not dropped.
	liveNames := make([]string, 0, len(live))
	for name := range live {
		liveNames = append(liveNames, name)
	}
	sort.Strings(liveNames)
	for _, name := range liveNames {
		if _, declared := desiredTables[name]; declared {
			continue
		}
		changes = append(changes, DBChange{
			Kind: "undocumented_table", Table: name, Status: "undocumented",
			Description: "exists in the database but not in schema.js",
		})
	}
	return changes, nil
}

func columnChanges(table SchemaTable, liveColumns map[string]liveColumn) []DBChange {
	var changes []DBChange
	declared := make(map[string]SchemaColumn, len(table.Columns))
	for _, column := range table.Columns {
		declared[column.Name] = column
	}
	for _, column := range table.Columns {
		live, exists := liveColumns[column.Name]
		if !exists {
			if column.Deprecated {
				continue
			}
			changes = append(changes, columnCreateChange(table.Name, column))
			continue
		}
		if column.Deprecated {
			changes = append(changes, DBChange{
				Kind: "drop_column", Table: table.Name, Column: column.Name, Status: "warning",
				SQL:    fmt.Sprintf("ALTER TABLE %s DROP COLUMN %s", quoteSQLIdent(table.Name), quoteSQLIdent(column.Name)),
				Reason: "the column is marked deprecated",
			})
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(live.typ), strings.TrimSpace(column.Type)) {
			changes = append(changes, DBChange{
				Kind: "change_column", Table: table.Name, Column: column.Name, Status: "manual",
				Diff:   &DBChangeDiff{Current: live.typ, Expected: column.Type},
				Reason: "SQLite cannot always change a column type in place",
				Action: "create a new column or table, copy the data, then swap",
			})
			continue
		}
		if live.notNull != column.NotNull {
			changes = append(changes, DBChange{
				Kind: "change_column", Table: table.Name, Column: column.Name, Status: "manual",
				Diff:   &DBChangeDiff{Current: boolLabel(live.notNull), Expected: boolLabel(column.NotNull)},
				Reason: "SQLite cannot change a column's nullability in place",
			})
		}
	}
	// Columns present in the database but not declared are reported, not dropped.
	liveNames := make([]string, 0, len(liveColumns))
	for name := range liveColumns {
		liveNames = append(liveNames, name)
	}
	sort.Strings(liveNames)
	for _, name := range liveNames {
		if _, ok := declared[name]; ok {
			continue
		}
		changes = append(changes, DBChange{
			Kind: "undocumented_column", Table: table.Name, Column: name, Status: "undocumented",
			Description: "exists in the database but not in schema.js",
		})
	}
	return changes
}

func columnCreateChange(table string, column SchemaColumn) DBChange {
	// SQLite cannot add a NOT NULL column without a default.
	if column.NotNull && len(column.Default) == 0 {
		return DBChange{
			Kind: "create_column", Table: table, Column: column.Name, Status: "manual",
			Reason: "SQLite cannot add a NOT NULL column without a default",
		}
	}
	return DBChange{
		Kind: "create_column", Table: table, Column: column.Name, Status: "safe",
		SQL: addColumnSQL(table, column),
	}
}

// ApplyChanges executes the changes whose ids are in ids. When ids is empty every
// safe change is applied. Returns how many statements ran.
func (d *Database) ApplyChanges(ctx context.Context, app App, changes []DBChange, ids map[string]bool) (int, error) {
	db, err := d.open(app.ID)
	if err != nil {
		return 0, err
	}
	applied := 0
	for _, change := range changes {
		if change.SQL == "" {
			continue
		}
		selected := ids[change.ID()]
		if len(ids) == 0 {
			selected = change.Status == "safe"
		}
		if !selected {
			continue
		}
		if err := rejectForbiddenSQL(change.SQL); err != nil {
			return applied, fmt.Errorf("serverless: apply %s: %w", change.ID(), err)
		}
		if _, err := db.ExecContext(ctx, change.SQL); err != nil {
			return applied, fmt.Errorf("serverless: apply %s: %w", change.ID(), err)
		}
		applied++
	}
	return applied, nil
}

func readLiveSchema(ctx context.Context, db *sql.DB) (map[string]map[string]liveColumn, error) {
	rows, err := db.QueryContext(ctx, "SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'")
	if err != nil {
		return nil, err
	}
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return nil, err
		}
		names = append(names, name)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	out := make(map[string]map[string]liveColumn, len(names))
	for _, name := range names {
		columns, err := readTableInfo(ctx, db, name)
		if err != nil {
			return nil, err
		}
		out[name] = columns
	}
	return out, nil
}

func readTableInfo(ctx context.Context, db *sql.DB, table string) (map[string]liveColumn, error) {
	rows, err := db.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", quoteSQLIdent(table)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]liveColumn)
	for rows.Next() {
		var (
			cid       int
			name      string
			typ       string
			notNull   int
			dfltValue any
			pk        int
		)
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dfltValue, &pk); err != nil {
			return nil, err
		}
		out[name] = liveColumn{name: name, typ: typ, notNull: notNull != 0}
	}
	return out, rows.Err()
}

func validateSchemaDescriptor(desired SchemaDescriptor) error {
	for _, table := range desired.Tables {
		if err := validateSchemaIdentifier(table.Name); err != nil {
			return fmt.Errorf("serverless: invalid table name: %w", err)
		}
		for _, column := range table.Columns {
			if err := validateSchemaIdentifier(column.Name); err != nil {
				return fmt.Errorf("serverless: table %q column: %w", table.Name, err)
			}
			if !validSchemaColumnType(column.Type) {
				return fmt.Errorf("serverless: table %q column %q has unsupported type %q", table.Name, column.Name, column.Type)
			}
			if err := validateSchemaDefault(column.Default); err != nil {
				return fmt.Errorf("serverless: table %q column %q default: %w", table.Name, column.Name, err)
			}
		}
	}
	return nil
}

func validateSchemaIdentifier(name string) error {
	if strings.TrimSpace(name) == "" || len(name) > 128 {
		return errors.New("name must be 1..128 bytes")
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return errors.New("name contains a control character")
		}
	}
	return nil
}

func validSchemaColumnType(typ string) bool {
	switch strings.ToUpper(strings.TrimSpace(typ)) {
	case "TEXT", "INTEGER", "REAL", "NUMERIC", "BLOB":
		return true
	default:
		return false
	}
}

func validateSchemaDefault(raw json.RawMessage) error {
	if len(raw) == 0 {
		return nil
	}
	var asFragment struct {
		SQL    string `json:"sql"`
		Params []any  `json:"params"`
	}
	if err := json.Unmarshal(raw, &asFragment); err == nil && asFragment.SQL != "" {
		if len(asFragment.Params) > 0 {
			return errors.New("parameterized SQL defaults are not allowed")
		}
		expr := strings.TrimSpace(asFragment.SQL)
		switch strings.ToUpper(expr) {
		case "CURRENT_TIMESTAMP", "CURRENT_DATE", "CURRENT_TIME", "NULL":
			return nil
		}
		return fmt.Errorf("unsafe SQL default expression %q", expr)
	}
	var asString string
	if err := json.Unmarshal(raw, &asString); err == nil {
		return nil
	}
	var asBool bool
	if err := json.Unmarshal(raw, &asBool); err == nil {
		return nil
	}
	var asNumber json.Number
	if err := json.Unmarshal(raw, &asNumber); err == nil {
		if _, err := strconv.ParseFloat(asNumber.String(), 64); err != nil {
			return fmt.Errorf("invalid numeric default %q", asNumber)
		}
		return nil
	}
	if strings.TrimSpace(string(raw)) == "null" {
		return nil
	}
	return errors.New("default must be a string, number, boolean, null or allowed SQL constant")
}

func createTableSQL(table SchemaTable) string {
	parts := make([]string, 0, len(table.Columns))
	for _, column := range table.Columns {
		parts = append(parts, "  "+columnDefinition(column))
	}
	return "CREATE TABLE " + quoteSQLIdent(table.Name) + " (\n" + strings.Join(parts, ",\n") + "\n)"
}

func addColumnSQL(table string, column SchemaColumn) string {
	def := quoteSQLIdent(column.Name) + " " + column.Type
	if column.NotNull {
		def += " NOT NULL"
	}
	if d := defaultClause(column.Default); d != "" {
		def += " DEFAULT " + d
	}
	return "ALTER TABLE " + quoteSQLIdent(table) + " ADD COLUMN " + def
}

func columnDefinition(column SchemaColumn) string {
	def := quoteSQLIdent(column.Name) + " " + column.Type
	if column.PrimaryKey {
		def += " PRIMARY KEY"
		if column.AutoIncrement {
			def += " AUTOINCREMENT"
		}
	}
	if column.NotNull && !column.PrimaryKey {
		def += " NOT NULL"
	}
	if column.Unique && !column.PrimaryKey {
		def += " UNIQUE"
	}
	if d := defaultClause(column.Default); d != "" {
		def += " DEFAULT " + d
	}
	return def
}

// defaultClause renders a column default: a raw sql fragment, a quoted string, a
// numeric/boolean literal, or nothing.
func defaultClause(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var asFragment struct {
		SQL    string `json:"sql"`
		Params []any  `json:"params"`
	}
	if err := json.Unmarshal(raw, &asFragment); err == nil && asFragment.SQL != "" {
		return asFragment.SQL
	}
	var asString string
	if err := json.Unmarshal(raw, &asString); err == nil {
		return "'" + strings.ReplaceAll(asString, "'", "''") + "'"
	}
	var asBool bool
	if err := json.Unmarshal(raw, &asBool); err == nil {
		if asBool {
			return "1"
		}
		return "0"
	}
	var asNumber json.Number
	if err := json.Unmarshal(raw, &asNumber); err == nil {
		return asNumber.String()
	}
	return ""
}

func quoteSQLIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func boolLabel(v bool) string {
	if v {
		return "NOT NULL"
	}
	return "NULL"
}
