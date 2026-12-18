package serverless

import (
	"encoding/json"
	"mime"
	"net/http"
	"path"
	"strings"

	"go.uber.org/zap"
)

// StaticServer serves the hosted Mini App front-end. It is mounted under a site
// base path; request paths are "/<appID>/<asset>".
type StaticServer struct {
	store  Store
	logger *zap.Logger
}

// NewStaticServer builds the static site handler.
func NewStaticServer(store Store, logger *zap.Logger) *StaticServer {
	if logger == nil {
		logger = zap.NewNop()
	}
	return &StaticServer{store: store, logger: logger}
}

type staticConfig struct {
	SPA       bool               `json:"spa"`
	Immutable []string           `json:"immutable"`
	Headers   []staticHeaderRule `json:"headers"`
	Redirects []staticRedirect   `json:"redirects"`
}

type staticHeaderRule struct {
	Path string            `json:"path"`
	Set  map[string]string `json:"set"`
}

type staticRedirect struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Status int    `json:"status"`
}

func parseStaticConfig(raw json.RawMessage) staticConfig {
	var cfg staticConfig
	// The "static" section may be a shorthand string or null; only objects apply.
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed[0] != '{' {
		return cfg
	}
	_ = json.Unmarshal(raw, &cfg)
	return cfg
}

// ServeHTTP implements http.Handler.
func (s *StaticServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	trimmed := strings.TrimPrefix(r.URL.Path, "/")
	appID, rest, _ := strings.Cut(trimmed, "/")
	if !validAppID(appID) {
		http.NotFound(w, r)
		return
	}
	// App-authored content: at minimum prevent MIME sniffing.
	w.Header().Set("X-Content-Type-Options", "nosniff")
	bundle, found, err := s.store.StaticBundle(r.Context(), appID)
	if err != nil || !found {
		http.NotFound(w, r)
		return
	}
	cfg := parseStaticConfig(bundle.Config)

	requestPath := "/" + rest
	if target, status, ok := matchRedirect(cfg.Redirects, requestPath); ok {
		http.Redirect(w, r, target, status)
		return
	}

	lookup := rest
	if lookup == "" {
		lookup = "index.html"
	}
	file, ok := bundle.Manifest[lookup]
	served := lookup
	if !ok && cfg.SPA && path.Ext(lookup) == "" {
		served = "index.html"
		file, ok = bundle.Manifest[served]
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	content, ok, err := s.store.StaticBlob(r.Context(), appID, file.Hash)
	if err != nil || !ok {
		http.NotFound(w, r)
		return
	}

	servedPath := "/" + served
	for _, rule := range cfg.Headers {
		if matchPath(rule.Path, servedPath) {
			for key, value := range rule.Set {
				if !staticHeaderAllowed(key) || strings.ContainsAny(value, "\r\n") {
					continue
				}
				w.Header().Set(key, value)
			}
		}
	}
	if contentType := mime.TypeByExtension(path.Ext(served)); contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	if isImmutable(cfg.Immutable, servedPath) {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(content)
}

// staticHeaderAllowed limits app-authored response headers to a safe allowlist
// on the shared public web origin; notably Set-Cookie, Location and arbitrary
// headers must not be app-controlled.
func staticHeaderAllowed(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "cache-control",
		"content-security-policy",
		"permissions-policy",
		"referrer-policy",
		"x-content-type-options",
		"x-frame-options",
		"cross-origin-opener-policy",
		"cross-origin-embedder-policy",
		"cross-origin-resource-policy":
		return true
	default:
		return false
	}
}

func matchRedirect(rules []staticRedirect, requestPath string) (string, int, bool) {
	for _, rule := range rules {
		if matchPath(rule.From, requestPath) {
			status := rule.Status
			if status == 0 {
				status = http.StatusMovedPermanently
			}
			return rule.To, status, true
		}
	}
	return "", 0, false
}

func isImmutable(patterns []string, servedPath string) bool {
	for _, pattern := range patterns {
		if matchPath(pattern, servedPath) {
			return true
		}
	}
	return false
}

// matchPath reports whether a rule (an exact path or a prefix ending in "/*")
// matches the request path.
func matchPath(pattern, requestPath string) bool {
	if strings.HasSuffix(pattern, "/*") {
		return strings.HasPrefix(requestPath, strings.TrimSuffix(pattern, "*"))
	}
	return pattern == requestPath
}
