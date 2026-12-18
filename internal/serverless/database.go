package serverless

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"

	sqlite "modernc.org/sqlite"
)

// installAuthorizerOnce installs a connection hook that denies ATTACH and DETACH
// on every physical connection. App ids are guessable from the numeric bot id, so
// without it one bot could ATTACH another app's database file and read or
// overwrite it. The hook is process-global, so it is installed once, before any
// serverless connection is opened.
var installAuthorizerOnce sync.Once

func installAuthorizer() {
	installAuthorizerOnce.Do(func() {
		sqlite.RegisterConnectionHook(func(driverConn sqlite.ExecQuerierContext, _ string) error {
			registerer, ok := driverConn.(sqlite.AuthorizerRegisterer)
			if !ok {
				return fmt.Errorf("serverless: driver does not support a connection authorizer")
			}
			return registerer.RegisterAuthorizer(func(action sqlite.AuthorizerActionCode, _, _, _, _ string) sqlite.AuthorizerReturnCode {
				switch action {
				case sqlite.AuthAttach, sqlite.AuthDetach:
					return sqlite.AuthorizerDeny
				default:
					return sqlite.AuthorizerOK
				}
			})
		})
	})
}

// dbRequest is one sdk.db operation: a parameterized SQL statement plus the
// result shape the caller wants.
type dbRequest struct {
	Mode   string `json:"mode"` // run | all | get | values
	SQL    string `json:"sql"`
	Params []any  `json:"params"`
}

// Database owns one SQLite database per app. A per-app background store keeps
// bot data isolated. The pure-Go modernc driver keeps the build cgo-free.
type Database struct {
	mu   sync.Mutex
	dir  string
	apps map[string]*sql.DB
}

// NewDatabase returns a database store. An empty dir keeps every app in a
// private in-memory database (used by tests); a directory keeps a file per app.
func NewDatabase(dir string) *Database {
	return &Database{dir: dir, apps: make(map[string]*sql.DB)}
}

// Close closes every open per-app database.
func (d *Database) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	var err error
	for id, db := range d.apps {
		if closeErr := db.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
		delete(d.apps, id)
	}
	return err
}

func (d *Database) open(appID string) (*sql.DB, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if db, ok := d.apps[appID]; ok {
		return db, nil
	}
	dsn := ":memory:"
	if d.dir != "" {
		if err := os.MkdirAll(d.dir, 0o700); err != nil {
			return nil, fmt.Errorf("serverless: create database dir: %w", err)
		}
		dsn = "file:" + filepath.Join(d.dir, appID+".sqlite")
	}
	installAuthorizer()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("serverless: open database for %s: %w", appID, err)
	}
	// One connection per app keeps changes()/last_insert_rowid() reliable and
	// serializes access to the single-writer SQLite file.
	db.SetMaxOpenConns(1)
	for _, pragma := range []string{
		"PRAGMA foreign_keys = OFF", // the platform deliberately runs without them
		"PRAGMA busy_timeout = 5000",
		"PRAGMA journal_mode = WAL",
	} {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, fmt.Errorf("serverless: %s: %w", pragma, err)
		}
	}
	d.apps[appID] = db
	return db, nil
}

// rejectForbiddenSQL denies statements that can touch files outside the app's
// database. SQLite's authorizer does not expose VACUUM INTO as ATTACH, so the
// leading keyword is checked here as well.
func rejectForbiddenSQL(sql string) error {
	s := strings.TrimSpace(sql)
	for {
		switch {
		case strings.HasPrefix(s, "--"):
			if i := strings.IndexByte(s, '\n'); i >= 0 {
				s = strings.TrimSpace(s[i+1:])
				continue
			}
			return errors.New("serverless: db request has no statement")
		case strings.HasPrefix(s, "/*"):
			end := strings.Index(s[2:], "*/")
			if end < 0 {
				return errors.New("serverless: unterminated SQL comment")
			}
			s = strings.TrimSpace(s[2+end+2:])
			continue
		}
		break
	}
	i := 0
	for i < len(s) && ((s[i] >= 'a' && s[i] <= 'z') || (s[i] >= 'A' && s[i] <= 'Z') || s[i] == '_') {
		i++
	}
	switch strings.ToUpper(s[:i]) {
	case "VACUUM", "ATTACH", "DETACH":
		return fmt.Errorf("serverless: %s statements are not allowed", strings.ToUpper(s[:i]))
	}
	return nil
}

// Execute runs one sdk.db request and returns the result JSON the runtime
// expects.
func (d *Database) Execute(ctx context.Context, app App, payload json.RawMessage) (json.RawMessage, error) {
	var req dbRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("serverless: malformed db request: %w", err)
	}
	if strings.TrimSpace(req.SQL) == "" {
		return nil, errors.New("serverless: db request has no sql")
	}
	if err := rejectForbiddenSQL(req.SQL); err != nil {
		return nil, err
	}
	db, err := d.open(app.ID)
	if err != nil {
		return nil, err
	}
	args := normalizeParams(req.Params)

	switch req.Mode {
	case "run":
		return executeRun(ctx, db, req.SQL, args)
	case "all", "get", "values":
		rows, err := queryRows(ctx, db, req.SQL, args)
		if err != nil {
			return nil, err
		}
		switch req.Mode {
		case "all":
			return json.Marshal(rows)
		case "get":
			if len(rows) == 0 {
				return json.RawMessage("null"), nil
			}
			return json.Marshal(rows[0])
		default: // values
			values := make([][]any, 0, len(rows))
			for _, row := range rows {
				values = append(values, rowSlice(row))
			}
			return json.Marshal(values)
		}
	default:
		return nil, fmt.Errorf("serverless: unknown db mode %q", req.Mode)
	}
}

// rowSlice returns a row's values in column order. queryRows preserves key order
// via orderedColumns.
func executeRun(ctx context.Context, db *sql.DB, sqlText string, args []any) (json.RawMessage, error) {
	if strings.Contains(strings.ToUpper(sqlText), "RETURNING") {
		rows, err := queryRows(ctx, db, sqlText, args)
		if err != nil {
			return nil, err
		}
		var changes, lastID int64
		if err := db.QueryRowContext(ctx, "SELECT changes(), last_insert_rowid()").Scan(&changes, &lastID); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{
			"rowsAffected":    changes,
			"lastInsertRowid": lastID,
			"rows":            rows,
		})
	}
	res, err := db.ExecContext(ctx, sqlText, args...)
	if err != nil {
		return nil, err
	}
	rowsAffected, _ := res.RowsAffected()
	lastID, _ := res.LastInsertId()
	return json.Marshal(map[string]any{
		"rowsAffected":    rowsAffected,
		"lastInsertRowid": lastID,
		"rows":            []any{},
	})
}

func queryRows(ctx context.Context, db *sql.DB, sqlText string, args []any) ([]orderedRow, error) {
	rows, err := db.QueryContext(ctx, sqlText, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out []orderedRow
	for rows.Next() {
		raw := make([]any, len(columns))
		holders := make([]any, len(columns))
		for i := range raw {
			holders[i] = &raw[i]
		}
		if err := rows.Scan(holders...); err != nil {
			return nil, err
		}
		values := make([]any, len(columns))
		for i, value := range raw {
			if b, ok := value.([]byte); ok {
				values[i] = string(b)
			} else {
				values[i] = value
			}
		}
		out = append(out, orderedRow{columns: columns, values: values})
	}
	return out, rows.Err()
}

// orderedRow keeps SQLite's column order so the values mode and JSON object
// output agree.
type orderedRow struct {
	columns []string
	values  []any
}

func (r orderedRow) MarshalJSON() ([]byte, error) {
	m := make(map[string]any, len(r.columns))
	for i, name := range r.columns {
		m[name] = r.values[i]
	}
	return json.Marshal(m)
}

func rowSlice(row orderedRow) []any {
	return row.values
}

// normalizeParams converts JSON-decoded values into types the SQLite driver
// accepts (notably bool -> 0/1 and integral floats -> int64).
func normalizeParams(params []any) []any {
	out := make([]any, len(params))
	for i, p := range params {
		out[i] = normalizeParam(p)
	}
	return out
}

func normalizeParam(p any) any {
	switch v := p.(type) {
	case bool:
		if v {
			return int64(1)
		}
		return int64(0)
	case float64:
		if v == math.Trunc(v) && v >= math.MinInt64 && v <= math.MaxInt64 {
			return int64(v)
		}
		return v
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n
		}
		return v.String()
	default:
		return p
	}
}

// DatabaseHost adapts a Database to the runtime SDK bridge. The Bot API and
// fetch calls remain unavailable until their phases are wired.
type DatabaseHost struct {
	UnavailableHost
	DB *Database
}

// DBCall implements Host.
func (h *DatabaseHost) DBCall(ctx context.Context, app App, payload json.RawMessage) (json.RawMessage, error) {
	if h.DB == nil {
		return nil, ErrHostUnavailable
	}
	return h.DB.Execute(ctx, app, payload)
}
