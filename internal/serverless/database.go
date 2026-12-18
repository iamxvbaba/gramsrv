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

var forbiddenPragmas = map[string]bool{
	"writable_schema":      true,
	"temp_store_directory": true,
	"data_store_directory": true,
}

// readOnlyQueryPragmas is the authorizer's allowlist of query-form PRAGMAs
// (no arguments). The prefilter rejects every argument/assignment form before
// it reaches SQLite. The authorizer callback cannot distinguish a NULL
// argument from an empty string (SQLite collapses both), so these names are
// limited to connection/app-local state and exclude process-wide limits such
// as hard_heap_limit, soft_heap_limit, and mmap_size. foreign_keys is
// deliberately absent because it mutates connection state even without a
// value in the authorizer callback's view.
var readOnlyQueryPragmas = map[string]bool{
	"busy_timeout":      true,
	"collation_list":    true,
	"compile_options":   true,
	"data_version":      true,
	"database_list":     true,
	"foreign_key_check": true,
	"freelist_count":    true,
	"integrity_check":   true,
	"journal_mode":      true,
	"page_count":        true,
	"pragma_list":       true,
	"quick_check":       true,
	"user_version":      true,
}

func pragmaAllowedByAuthorizer(name, argument string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" || forbiddenPragmas[name] {
		return false
	}
	if readOnlyPragmaWithArgs[name] {
		return true
	}
	return argument == "" && readOnlyQueryPragmas[name]
}

func installAuthorizer() {
	installAuthorizerOnce.Do(func() {
		sqlite.RegisterConnectionHook(func(driverConn sqlite.ExecQuerierContext, _ string) error {
			registerer, ok := driverConn.(sqlite.AuthorizerRegisterer)
			if !ok {
				return fmt.Errorf("serverless: driver does not support a connection authorizer")
			}
			return registerer.RegisterAuthorizer(func(action sqlite.AuthorizerActionCode, arg1, arg2, _, _ string) sqlite.AuthorizerReturnCode {
				switch action {
				case sqlite.AuthAttach, sqlite.AuthDetach:
					return sqlite.AuthorizerDeny
				case sqlite.AuthPragma:
					if !pragmaAllowedByAuthorizer(arg1, arg2) {
						return sqlite.AuthorizerDeny
					}
				case sqlite.AuthFunction:
					if strings.EqualFold(strings.TrimSpace(arg1), "load_extension") {
						return sqlite.AuthorizerDeny
					}
				}
				return sqlite.AuthorizerOK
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
	// Connection setup runs from the DSN before the connection hook installs
	// the strict authorizer, so the platform's own PRAGMA assignments do not
	// need to be exempted from the read-only PRAGMA allowlist.
	//   foreign_keys=0: the platform deliberately runs without them.
	dsn += "?_busy_timeout=5000&_foreign_keys=0&_journal_mode=WAL"
	installAuthorizer()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("serverless: open database for %s: %w", appID, err)
	}
	// One connection per app keeps changes()/last_insert_rowid() reliable and
	// serializes access to the single-writer SQLite file.
	db.SetMaxOpenConns(1)
	d.apps[appID] = db
	return db, nil
}

// readOnlyPragmaWithArgs lists schema-introspection PRAGMAs that legitimately
// use the function-call form (PRAGMA table_info(t)) without changing files or
// connection state.
var readOnlyPragmaWithArgs = map[string]bool{
	"table_info":       true,
	"table_xinfo":      true,
	"table_list":       true,
	"index_info":       true,
	"index_list":       true,
	"index_xinfo":      true,
	"foreign_key_list": true,
}

const (
	sqliteTriggerNone uint8 = iota
	sqliteTriggerHeader
	sqliteTriggerBody
	sqliteTriggerDone
)

func isSQLiteTriggerBodyStart(word string) bool {
	switch word {
	case "SELECT", "VALUES", "INSERT", "REPLACE", "UPDATE", "DELETE", "WITH":
		return true
	}
	return false
}

// splitSQLStatements splits sqlText on top-level semicolons while respecting
// SQLite string/identifier quotes, comments, and CREATE TRIGGER bodies.
//
// Trigger handling deliberately does not count BEGIN/CASE/END keywords:
// SQLite allows those keywords as unquoted identifiers (for example a column
// named begin or end), and keyword counting could swallow following statements.
// Instead it finds the outer BEGIN by requiring its next token to start a
// trigger step (SELECT/INSERT/UPDATE/DELETE/...), then treats a top-level
// semicolon as the end of a trigger step and recognizes END only at the start
// of a trigger step. This mirrors SQLite's trigger grammar without depending
// on identifier-valued keywords inside expressions.
func splitSQLStatements(sqlText string) ([]string, error) {
	var out []string
	start := 0
	firstWord, secondWord, thirdWord := "", "", ""
	words := 0
	var triggerState uint8
	triggerBeginCandidate := false
	triggerAtStmtStart := false
	triggerParenDepth := 0

	resetStatement := func() {
		firstWord, secondWord, thirdWord = "", "", ""
		words = 0
		triggerState = sqliteTriggerNone
		triggerBeginCandidate = false
		triggerAtStmtStart = false
		triggerParenDepth = 0
	}
	splitAt := func(pos int) {
		out = append(out, sqlText[start:pos])
		start = pos + 1
		resetStatement()
	}
	unexpectedAfterTrigger := func() error {
		return errors.New("serverless: unexpected token after CREATE TRIGGER END")
	}
	consumeSignificantToken := func() error {
		switch triggerState {
		case sqliteTriggerHeader:
			triggerBeginCandidate = false
		case sqliteTriggerBody:
			triggerAtStmtStart = false
		case sqliteTriggerDone:
			return unexpectedAfterTrigger()
		}
		return nil
	}
	consumePunctuation := func(c byte) error {
		if err := consumeSignificantToken(); err != nil {
			return err
		}
		if triggerState == sqliteTriggerBody {
			switch c {
			case '(':
				triggerParenDepth++
			case ')':
				if triggerParenDepth > 0 {
					triggerParenDepth--
				}
			}
		}
		return nil
	}
	handleWord := func(word string) error {
		upper := strings.ToUpper(word)
		if triggerState == sqliteTriggerNone {
			switch words {
			case 0:
				firstWord = upper
			case 1:
				secondWord = upper
			case 2:
				thirdWord = upper
			}
			if words < 3 {
				words++
			}
			if firstWord == "CREATE" && words >= 2 {
				if secondWord == "TRIGGER" ||
					((secondWord == "TEMP" || secondWord == "TEMPORARY") && thirdWord == "TRIGGER") {
					triggerState = sqliteTriggerHeader
					triggerBeginCandidate = false
				}
			}
			return nil
		}
		switch triggerState {
		case sqliteTriggerHeader:
			if triggerBeginCandidate {
				triggerBeginCandidate = false
				if isSQLiteTriggerBodyStart(upper) {
					triggerState = sqliteTriggerBody
					triggerAtStmtStart = false
					triggerParenDepth = 0
					return nil
				}
			}
			if upper == "BEGIN" {
				triggerBeginCandidate = true
			}
		case sqliteTriggerBody:
			if triggerAtStmtStart && upper == "END" {
				triggerState = sqliteTriggerDone
				triggerAtStmtStart = false
				return nil
			}
			triggerAtStmtStart = false
		case sqliteTriggerDone:
			return unexpectedAfterTrigger()
		}
		return nil
	}
	for i := 0; i < len(sqlText); i++ {
		c := sqlText[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			continue
		case c == '-' && i+1 < len(sqlText) && sqlText[i+1] == '-':
			// SQLite's -- comment ends only at LF (or EOF); CR is ordinary
			// comment text and must not desynchronize trigger detection.
			for i < len(sqlText) && sqlText[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(sqlText) && sqlText[i+1] == '*':
			end := strings.Index(sqlText[i+2:], "*/")
			if end < 0 {
				return nil, errors.New("serverless: unterminated SQL comment")
			}
			i += end + 3
		case c == '\'' || c == '"' || c == '`':
			if err := consumeSignificantToken(); err != nil {
				return nil, err
			}
			quote := c
			i++
			closed := false
			for i < len(sqlText) {
				if sqlText[i] == quote {
					if i+1 < len(sqlText) && sqlText[i+1] == quote {
						i += 2
						continue
					}
					closed = true
					break
				}
				i++
			}
			if !closed {
				return nil, errors.New("serverless: unterminated SQL string")
			}
		case c == '[':
			if err := consumeSignificantToken(); err != nil {
				return nil, err
			}
			end := strings.IndexByte(sqlText[i+1:], ']')
			if end < 0 {
				return nil, errors.New("serverless: unterminated SQL identifier")
			}
			i += end + 1
		case isSQLiteWordStart(c):
			j := i + 1
			for j < len(sqlText) && isSQLiteWordByte(sqlText[j]) {
				j++
			}
			if err := handleWord(sqlText[i:j]); err != nil {
				return nil, err
			}
			i = j - 1
		case c == ';':
			switch triggerState {
			case sqliteTriggerNone, sqliteTriggerDone:
				splitAt(i)
			case sqliteTriggerHeader:
				return nil, errors.New("serverless: malformed CREATE TRIGGER statement")
			case sqliteTriggerBody:
				if !triggerAtStmtStart && triggerParenDepth == 0 {
					triggerAtStmtStart = true
				}
			}
		default:
			if err := consumePunctuation(c); err != nil {
				return nil, err
			}
		}
	}
	out = append(out, sqlText[start:])
	return out, nil
}

func isSQLiteWordStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c >= 0x80
}

func isSQLiteWordByte(c byte) bool {
	return isSQLiteWordStart(c) || (c >= '0' && c <= '9') || c == '$'
}

// trimSQLPrefix skips leading whitespace and SQL comments.
func trimSQLPrefix(s string) (string, error) {
	pos, err := skipSQLSpaceAndComments(s, 0)
	if err != nil {
		return "", err
	}
	return s[pos:], nil
}

func readSQLIdent(s string, i int) (string, int) {
	start := i
	for i < len(s) && ((s[i] >= 'a' && s[i] <= 'z') || (s[i] >= 'A' && s[i] <= 'Z') || (s[i] >= '0' && s[i] <= '9') || s[i] == '_') {
		i++
	}
	return s[start:i], i
}

// skipSQLSpaceAndComments skips SQLite whitespace and SQL comments. SQLite
// accepts whitespace and comments between every token of a PRAGMA statement
// (for example "PRAGMA main . cache_size/*x*/= 17"), so assignment detection
// must normalize them before inspecting the pragma tail.
func skipSQLSpaceAndComments(s string, i int) (int, error) {
	for {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r' || s[i] == '\f' || s[i] == '\v') {
			i++
		}
		if i+1 < len(s) && s[i] == '-' && s[i+1] == '-' {
			i += 2
			// SQLite comments run to LF (or EOF), not CR.
			for i < len(s) && s[i] != '\n' {
				i++
			}
			continue
		}
		if i+1 < len(s) && s[i] == '/' && s[i+1] == '*' {
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				return 0, errors.New("serverless: unterminated SQL comment")
			}
			i += 2 + end + 2
			continue
		}
		return i, nil
	}
}

// rejectForbiddenSQL enforces single-statement requests and denies statements
// that can touch files outside the app's database. SQLite's authorizer also
// blocks ATTACH/DETACH and forbidden pragmas on every connection; this is the
// fast, explicit pre-check.
func rejectForbiddenSQL(sql string) error {
	raw, err := splitSQLStatements(sql)
	if err != nil {
		return err
	}
	var statements []string
	for _, chunk := range raw {
		s, err := trimSQLPrefix(chunk)
		if err != nil {
			return err
		}
		if strings.TrimSpace(s) != "" {
			statements = append(statements, s)
		}
	}
	if len(statements) == 0 {
		return errors.New("serverless: db request has no statement")
	}
	if len(statements) > 1 {
		return errors.New("serverless: only a single SQL statement is allowed")
	}
	s := statements[0]
	keyword, next := readSQLIdent(s, 0)
	upper := strings.ToUpper(keyword)
	switch upper {
	case "VACUUM", "ATTACH", "DETACH":
		return fmt.Errorf("serverless: %s statements are not allowed", upper)
	case "PRAGMA":
		rest := s[next:]
		pos, err := skipSQLSpaceAndComments(rest, 0)
		if err != nil {
			return err
		}
		name, after := readSQLIdent(rest, pos)
		if name == "" {
			return errors.New("serverless: malformed PRAGMA statement")
		}
		pos, err = skipSQLSpaceAndComments(rest, after)
		if err != nil {
			return err
		}
		// Accept an optional schema prefix: PRAGMA main.table_info(t).
		if pos < len(rest) && rest[pos] == '.' {
			pos, err = skipSQLSpaceAndComments(rest, pos+1)
			if err != nil {
				return err
			}
			name, after = readSQLIdent(rest, pos)
			if name == "" {
				return errors.New("serverless: malformed PRAGMA statement")
			}
			pos, err = skipSQLSpaceAndComments(rest, after)
			if err != nil {
				return err
			}
		}
		lowerName := strings.ToLower(name)
		tail := rest[pos:]
		if forbiddenPragmas[lowerName] {
			return fmt.Errorf("serverless: PRAGMA %s is not allowed", lowerName)
		}
		switch {
		case strings.HasPrefix(tail, "="):
			return fmt.Errorf("serverless: PRAGMA %s assignment is not allowed", lowerName)
		case strings.HasPrefix(tail, "("):
			if !readOnlyPragmaWithArgs[lowerName] {
				return fmt.Errorf("serverless: PRAGMA %s with arguments is not allowed", lowerName)
			}
		case tail != "":
			return fmt.Errorf("serverless: PRAGMA %s with arguments is not allowed", lowerName)
		}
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
