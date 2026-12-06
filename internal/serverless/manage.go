package serverless

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"

	"go.uber.org/zap"
)

// defaultMaxBodyBytes bounds JSON request bodies. Deploy batches are the large
// ones; static blobs use defaultMaxBlobBytes.
const defaultMaxBodyBytes = 8 << 20

// defaultMaxBlobBytes bounds a single static file upload, matching the platform's
// 50 MB per-file upload cap.
const defaultMaxBlobBytes = 50 << 20

// Config configures the management API server.
type Config struct {
	// Store is required.
	Store Store
	// Engine executes modules. Nil selects StubEngine.
	Engine Engine
	// Database, when set alongside an engine implementing SchemaEngine, enables
	// schema diffing (deploy) and migrations (migrate).
	Database *Database
	// Logger is optional.
	Logger *zap.Logger
	// PublicBaseURL is the origin advertised for hosted Mini App static sites.
	PublicBaseURL string
	// SiteBasePath is the path prefix hosted Mini App sites are served under;
	// empty means "/app". It is used to stamp the URL reported to the CLI.
	SiteBasePath string
	// MaxBodyBytes bounds request bodies. Zero selects the default.
	MaxBodyBytes int64
}

// Server implements the Telegram Serverless (tgcloud) management API that the
// official @tgcloud/cli speaks. It is mounted under a configurable path prefix;
// request paths here are relative to that prefix.
type Server struct {
	store         Store
	engine        Engine
	database      *Database
	schemaEngine  SchemaEngine
	logger        *zap.Logger
	publicBaseURL string
	siteBasePath  string
	maxBody       int64

	pendingMu sync.Mutex
	pending   map[string][]DBChange

	runMu   sync.Mutex
	runSems map[string]chan struct{}
}

// maxConcurrentRunsPerApp bounds how many Node executions one app can have in
// flight, so a single token cannot queue every other app behind the runtime.
const maxConcurrentRunsPerApp = 4

// NewServer builds a management API server.
func NewServer(cfg Config) (*Server, error) {
	if cfg.Store == nil {
		return nil, errors.New("serverless: store is required")
	}
	if cfg.Engine == nil {
		cfg.Engine = NewStubEngine()
	}
	if cfg.Logger == nil {
		cfg.Logger = zap.NewNop()
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = defaultMaxBodyBytes
	}
	s := &Server{
		store:         cfg.Store,
		engine:        cfg.Engine,
		database:      cfg.Database,
		logger:        cfg.Logger,
		publicBaseURL: strings.TrimRight(strings.TrimSpace(cfg.PublicBaseURL), "/"),
		siteBasePath:  siteBasePath(cfg.SiteBasePath),
		maxBody:       cfg.MaxBodyBytes,
		pending:       make(map[string][]DBChange),
		runSems:       make(map[string]chan struct{}),
	}
	if schemaEngine, ok := cfg.Engine.(SchemaEngine); ok && cfg.Database != nil {
		s.schemaEngine = schemaEngine
	}
	return s, nil
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/capabilities" {
		if r.Method != http.MethodGet {
			s.methodNotAllowed(w, http.MethodGet)
			return
		}
		s.writeResult(w, http.StatusOK, capabilities())
		return
	}

	appID, action, ok := splitManagePath(r.URL.Path)
	if !ok {
		s.writeError(w, http.StatusNotFound, "not found", "NOT_FOUND", nil)
		return
	}
	app, ok := s.authenticate(r, appID)
	if !ok {
		s.writeError(w, http.StatusUnauthorized, "invalid or missing CLI access token", "UNAUTHORIZED", nil)
		return
	}
	s.route(w, r, app, action)
}

func (s *Server) authenticate(r *http.Request, appID string) (App, bool) {
	const prefix = "Bearer "
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, prefix) {
		return App{}, false
	}
	token := strings.TrimSpace(strings.TrimPrefix(header, prefix))
	if token == "" {
		return App{}, false
	}
	app, ok, err := s.store.Authenticate(r.Context(), token)
	if err != nil {
		s.logger.Warn("serverless authenticate failed", zap.Error(err))
		return App{}, false
	}
	if !ok || app.ID != appID {
		return App{}, false
	}
	return app, true
}

func (s *Server) route(w http.ResponseWriter, r *http.Request, app App, action string) {
	switch {
	case action == "get":
		s.handleGet(w, r, app)
	case action == "deploy":
		s.handleDeploy(w, r, app)
	case action == "run":
		s.handleRun(w, r, app)
	case action == "webhook":
		s.handleWebhook(w, r, app)
	case action == "webhook/sync":
		s.handleWebhookSync(w, r, app)
	case action == "migrate":
		s.handleMigrate(w, r, app)
	case action == "static/prepare":
		s.handleStaticPrepare(w, r, app)
	case strings.HasPrefix(action, "static/blob/"):
		s.handleStaticBlob(w, r, app, strings.TrimPrefix(action, "static/blob/"))
	default:
		s.writeError(w, http.StatusNotFound, "unknown management action", "NOT_FOUND", nil)
	}
}

func (s *Server) handleGet(w http.ResponseWriter, r *http.Request, app App) {
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, http.MethodGet)
		return
	}
	snapshot, err := s.store.Snapshot(r.Context(), app.ID)
	if err != nil {
		s.storeError(w, err)
		return
	}
	s.writeResult(w, http.StatusOK, s.snapshotBody(app.ID, snapshot))
}

type deployRequest struct {
	Manifest         *[]string         `json:"manifest"`
	ChangedSources   map[string]string `json:"changed_sources"`
	Static           json.RawMessage   `json:"static"`
	ExpectedRevision *int64            `json:"expected_revision"`
}

func (s *Server) handleDeploy(w http.ResponseWriter, r *http.Request, app App) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, http.MethodPost)
		return
	}
	var req deployRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	in := DeployInput{
		Manifest:         req.Manifest,
		ChangedSources:   req.ChangedSources,
		ExpectedRevision: req.ExpectedRevision,
	}
	if len(req.Static) > 0 && string(req.Static) != "null" {
		static, err := parseStaticSection(req.Static)
		if err != nil {
			s.writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST", nil)
			return
		}
		in.Static = static
	}

	result, err := s.store.Deploy(r.Context(), app.ID, in)
	if err != nil {
		s.storeError(w, err)
		return
	}
	dbChanges := s.recomputeChanges(r.Context(), app, result.CanonicalModules)
	body := map[string]any{
		"revision":          result.Revision,
		"canonical_modules": modulesOrEmpty(result.CanonicalModules),
	}
	if len(dbChanges) > 0 {
		body["db_changes"] = dbChanges
	}
	if result.StaticIncluded {
		body["static"] = s.siteWithURL(app.ID, result.Static)
	}
	s.writeResult(w, http.StatusOK, body)
}

func parseStaticSection(raw json.RawMessage) (*StaticRequest, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, errors.New("static section must be an object")
	}
	hashRaw, ok := fields["hash"]
	if !ok {
		return nil, errors.New("static section must set a hash or false")
	}
	var hash string
	if err := json.Unmarshal(hashRaw, &hash); err == nil {
		if hash == "" {
			return nil, errors.New("static section hash must not be empty")
		}
		return &StaticRequest{Hash: hash}, nil
	}
	var remove bool
	if err := json.Unmarshal(hashRaw, &remove); err == nil {
		if remove {
			return nil, errors.New("static section hash must be a string or false")
		}
		return &StaticRequest{Remove: true}, nil
	}
	return nil, errors.New("static section hash must be a string or false")
}

type runRequest struct {
	Module  string            `json:"module"`
	Sources map[string]string `json:"sources"`
	Args    any               `json:"args"`
	Ctx     any               `json:"ctx"`
}

func (s *Server) handleRun(w http.ResponseWriter, r *http.Request, app App) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, http.MethodPost)
		return
	}
	var req runRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if req.Module == "" {
		s.writeError(w, http.StatusBadRequest, "module is required", "BAD_REQUEST", nil)
		return
	}
	if !runnableModule(req.Module) {
		s.writeError(w, http.StatusBadRequest, "module is not runnable", "BAD_REQUEST", nil)
		return
	}
	if _, ok := req.Sources[req.Module]; !ok {
		s.writeError(w, http.StatusBadRequest, "module is not present in sources", "BAD_REQUEST", nil)
		return
	}
	if !s.acquireRun(app.ID) {
		s.writeError(w, http.StatusTooManyRequests, "too many concurrent runs", "RATE_LIMITED", map[string]any{"retry_after": 1})
		return
	}
	defer s.releaseRun(app.ID)

	result, err := s.engine.Run(r.Context(), app, req.Module, req.Sources, req.Args, req.Ctx)
	if err != nil {
		logs := result.Log
		if logs == nil {
			logs = []LogEntry{}
		}
		s.writeError(w, http.StatusBadRequest, err.Error(), "RUN_FAILED", map[string]any{"log": logs, "time": result.Time})
		return
	}
	if result.Log == nil {
		result.Log = []LogEntry{}
	}
	s.writeResult(w, http.StatusOK, map[string]any{
		"log":    result.Log,
		"result": result.Result,
		"time":   result.Time,
	})
}

func (s *Server) handleWebhook(w http.ResponseWriter, r *http.Request, app App) {
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, http.MethodGet)
		return
	}
	snapshot, err := s.store.Snapshot(r.Context(), app.ID)
	if err != nil {
		s.storeError(w, err)
		return
	}
	s.writeResult(w, http.StatusOK, webhookStatus(snapshot.CanonicalModules))
}

func (s *Server) handleWebhookSync(w http.ResponseWriter, r *http.Request, app App) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, http.MethodPost)
		return
	}
	var req struct {
		DropPendingUpdates bool `json:"drop_pending_updates"`
	}
	if !s.decodeJSONOptional(w, r, &req) {
		return
	}
	snapshot, err := s.store.Snapshot(r.Context(), app.ID)
	if err != nil {
		s.storeError(w, err)
		return
	}
	s.writeResult(w, http.StatusOK, webhookStatus(snapshot.CanonicalModules))
}

func (s *Server) handleMigrate(w http.ResponseWriter, r *http.Request, app App) {
	var req struct {
		Apply  []string `json:"apply"`
		Schema string   `json:"schema"`
		DryRun bool     `json:"dry_run"`
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		if !s.decodeJSONOptional(w, r, &req) {
			return
		}
	default:
		s.methodNotAllowed(w, http.MethodGet+", "+http.MethodPost)
		return
	}

	if s.schemaEngine == nil || s.database == nil {
		// No runtime: nothing can be diffed or applied.
		s.writeResult(w, http.StatusOK, map[string]any{"db_changes": []DBChange{}})
		return
	}

	snapshot, err := s.store.Snapshot(r.Context(), app.ID)
	if err != nil {
		s.storeError(w, err)
		return
	}

	if !req.DryRun && len(req.Apply) > 0 {
		ids := make(map[string]bool, len(req.Apply))
		for _, id := range req.Apply {
			ids[id] = true
		}
		// Apply against the currently pending set so ids resolve to real SQL.
		pending := s.pendingChanges(r.Context(), app, snapshot.CanonicalModules)
		if _, err := s.database.ApplyChanges(r.Context(), app, pending, ids); err != nil {
			s.storeError(w, err)
			return
		}
	}

	changes := s.recomputeChanges(r.Context(), app, snapshot.CanonicalModules)
	s.writeResult(w, http.StatusOK, map[string]any{"db_changes": changes})
}

// recomputeChanges diffs the deployed schema against the live database, caches
// the result, and returns it. It is a no-op without a schema engine and database.
func (s *Server) recomputeChanges(ctx context.Context, app App, modules map[string]string) []DBChange {
	if s.schemaEngine == nil || s.database == nil {
		return nil
	}
	if _, ok := modules["schema"]; !ok {
		s.setPending(app.ID, nil)
		return nil
	}
	descriptor, err := s.schemaEngine.Schema(ctx, app, modules)
	if err != nil {
		s.logger.Warn("serverless schema evaluation failed", zap.String("app", app.ID), zap.Error(err))
		return nil
	}
	changes, err := s.database.SchemaChanges(ctx, app, descriptor)
	if err != nil {
		s.logger.Warn("serverless schema diff failed", zap.String("app", app.ID), zap.Error(err))
		return nil
	}
	s.setPending(app.ID, changes)
	return changes
}

// pendingChanges returns the cached changes, computing them if absent.
func (s *Server) pendingChanges(ctx context.Context, app App, modules map[string]string) []DBChange {
	s.pendingMu.Lock()
	cached, ok := s.pending[app.ID]
	s.pendingMu.Unlock()
	if ok {
		return cached
	}
	return s.recomputeChanges(ctx, app, modules)
}

func (s *Server) setPending(appID string, changes []DBChange) {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	s.pending[appID] = changes
}

type staticPrepareRequest struct {
	Manifest map[string]StaticFile `json:"manifest"`
	Config   json.RawMessage       `json:"config"`
}

func (s *Server) handleStaticPrepare(w http.ResponseWriter, r *http.Request, app App) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, http.MethodPost)
		return
	}
	var req staticPrepareRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	prepared, err := s.store.PrepareStatic(r.Context(), app.ID, req.Manifest, req.Config)
	if err != nil {
		s.storeError(w, err)
		return
	}
	if prepared.Missing == nil {
		prepared.Missing = []string{}
	}
	s.writeResult(w, http.StatusOK, prepared)
}

func (s *Server) handleStaticBlob(w http.ResponseWriter, r *http.Request, app App, hash string) {
	if r.Method != http.MethodPut {
		s.methodNotAllowed(w, http.MethodPut)
		return
	}
	if !isHexHash(hash) {
		s.writeError(w, http.StatusBadRequest, "invalid blob hash", "BAD_REQUEST", nil)
		return
	}
	limit := int64(defaultMaxBlobBytes)
	if s.maxBody > limit {
		limit = s.maxBody
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "could not read blob body", "BAD_REQUEST", nil)
		return
	}
	if int64(len(data)) > limit {
		s.writeError(w, http.StatusRequestEntityTooLarge, "blob exceeds the maximum size", "BLOB_TOO_LARGE", nil)
		return
	}
	if err := s.store.PutBlob(r.Context(), app.ID, hash, r.URL.Query().Get("bundle"), data); err != nil {
		s.storeError(w, err)
		return
	}
	s.writeResult(w, http.StatusOK, true)
}

func (s *Server) snapshotBody(appID string, snapshot Snapshot) map[string]any {
	body := map[string]any{
		"revision":          snapshot.Revision,
		"canonical_modules": modulesOrEmpty(snapshot.CanonicalModules),
	}
	if site := s.siteWithURL(appID, snapshot.Static); site != nil {
		body["static"] = site
	}
	return body
}

func (s *Server) siteWithURL(appID string, site *StaticSite) *StaticSite {
	if site == nil {
		return nil
	}
	out := *site
	if s.publicBaseURL != "" {
		out.URL = s.publicBaseURL + s.siteBasePath + "/" + appID + "/"
	}
	return &out
}

func (s *Server) releaseRun(appID string) {
	s.runMu.Lock()
	sem := s.runSems[appID]
	s.runMu.Unlock()
	if sem != nil {
		select {
		case <-sem:
		default:
		}
	}
}

// acquireRun takes a per-app run slot, returning false when the app already has
// the maximum number of runs in flight.
func (s *Server) acquireRun(appID string) bool {
	s.runMu.Lock()
	sem, ok := s.runSems[appID]
	if !ok {
		sem = make(chan struct{}, maxConcurrentRunsPerApp)
		s.runSems[appID] = sem
	}
	s.runMu.Unlock()
	select {
	case sem <- struct{}{}:
		return true
	default:
		return false
	}
}

// siteBasePath normalizes the configured site prefix to "/name".
func siteBasePath(raw string) string {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	if base == "" || !strings.HasPrefix(base, "/") {
		return "/app"
	}
	return base
}

func webhookStatus(modules map[string]string) map[string]any {
	updates := allowedUpdates(modules)
	if updates == nil {
		updates = []string{}
	}
	return map[string]any{
		"url":                  "",
		"allowed_updates":      updates,
		"pending_update_count": 0,
		"expected": map[string]any{
			"url":             "",
			"allowed_updates": updates,
		},
		"in_sync": true,
	}
}

func (s *Server) decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, s.maxBody)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		s.writeError(w, http.StatusBadRequest, "invalid JSON body", "BAD_REQUEST", nil)
		return false
	}
	return true
}

func (s *Server) decodeJSONOptional(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, s.maxBody)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil && !errors.Is(err, io.EOF) {
		s.writeError(w, http.StatusBadRequest, "invalid JSON body", "BAD_REQUEST", nil)
		return false
	}
	return true
}

func (s *Server) storeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrAppNotFound):
		s.writeError(w, http.StatusNotFound, "app not found", "NOT_FOUND", nil)
	case errors.Is(err, ErrStaticBundleUnavailable):
		s.writeError(w, http.StatusGone, "static bundle is not prepared", "STATIC_NOT_PREPARED", nil)
	case errors.Is(err, ErrHashMismatch):
		s.writeError(w, http.StatusBadRequest, err.Error(), "HASH_MISMATCH", nil)
	case errors.Is(err, ErrUnknownModule):
		s.writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST", nil)
	default:
		var mismatch *RevisionMismatchError
		if errors.As(err, &mismatch) {
			s.writeError(w, http.StatusConflict, mismatch.Error(), "REVISION_MISMATCH", map[string]any{
				"expected_revision": mismatch.Expected,
				"current_revision":  mismatch.Current,
			})
			return
		}
		s.logger.Warn("serverless request failed", zap.Error(err))
		s.writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST", nil)
	}
}

func (s *Server) methodNotAllowed(w http.ResponseWriter, allowed string) {
	w.Header().Set("Allow", allowed)
	s.writeError(w, http.StatusMethodNotAllowed, "method not allowed", "METHOD_NOT_ALLOWED", nil)
}

func (s *Server) writeResult(w http.ResponseWriter, status int, result any) {
	s.writeEnvelope(w, status, map[string]any{"ok": true, "result": result})
}

func (s *Server) writeError(w http.ResponseWriter, status int, description, errorType string, parameters any) {
	envelope := map[string]any{
		"ok":          false,
		"description": description,
		"error_code":  status,
	}
	if errorType != "" {
		envelope["error_type"] = errorType
	}
	if parameters != nil {
		envelope["parameters"] = parameters
	}
	s.writeEnvelope(w, status, envelope)
}

func (s *Server) writeEnvelope(w http.ResponseWriter, status int, envelope any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(envelope)
}

func splitManagePath(path string) (appID, action string, ok bool) {
	trimmed := strings.Trim(path, "/")
	if trimmed == "" {
		return "", "", false
	}
	segments := strings.Split(trimmed, "/")
	if len(segments) < 3 || segments[1] != "manage" {
		return "", "", false
	}
	appID = segments[0]
	if !validAppID(appID) {
		return "", "", false
	}
	return appID, strings.Join(segments[2:], "/"), true
}

func modulesOrEmpty(modules map[string]string) map[string]string {
	if modules == nil {
		return map[string]string{}
	}
	return modules
}

func runnableModule(name string) bool {
	return strings.HasPrefix(name, "handlers/") || strings.HasPrefix(name, "endpoints/")
}

func isHexHash(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'f', r >= 'A' && r <= 'F':
		default:
			return false
		}
	}
	return true
}
