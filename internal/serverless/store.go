package serverless

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// App identifies one bot's serverless project. ID is the public "app<id>" URL
// segment and token prefix; BotID is the numeric bot user id the project belongs
// to.
type App struct {
	ID    string
	BotID int64
}

// StaticSite is the deployed Mini App front-end. Hash is the server-computed
// bundle id; URL is stamped by the management server from the configured public
// origin.
type StaticSite struct {
	Hash string `json:"hash"`
	URL  string `json:"url,omitempty"`
}

// StaticFile is one entry of a static upload manifest.
type StaticFile struct {
	Hash string `json:"hash"`
	Size int64  `json:"size"`
}

// StaticPrepare is the response to POST /static/prepare. Missing lists the file
// hashes the CLI still has to upload before the bundle can be committed.
type StaticPrepare struct {
	Hash      string   `json:"hash"`
	Missing   []string `json:"missing"`
	ExpiresAt int64    `json:"expires_at"`
}

// DeployInput is one POST /deploy request.
type DeployInput struct {
	// Manifest, when non-nil, is the full module set: modules absent from it are
	// deleted. Nil leaves the deployed modules untouched (a static-only push).
	Manifest *[]string
	// ChangedSources carries the new content for changed modules in the manifest.
	ChangedSources map[string]string
	// Static, when non-nil, updates the hosted site.
	Static *StaticRequest
	// ExpectedRevision is the revision the CLI last synced; nil is unconditional.
	ExpectedRevision *int64
}

// StaticRequest is the parsed "static" section of a deploy: either a bundle to
// point the site at, or a removal.
type StaticRequest struct {
	Remove bool
	Hash   string
}

// DeployResult is the applied state plus any pending schema changes.
type DeployResult struct {
	Revision         int64
	CanonicalModules map[string]string
	DBChanges        []DBChange
	Static           *StaticSite
	// StaticIncluded reports whether the request carried a static section, so the
	// response can include "static" (possibly null) exactly when the CLI expects it.
	StaticIncluded bool
}

// Store persists serverless projects. MemoryStore is the only implementation
// today; a Postgres-backed one can implement the same interface without changing
// the management API.
type Store interface {
	// Authenticate resolves a bearer token to its app. Unknown or malformed tokens
	// return ok=false.
	Authenticate(ctx context.Context, token string) (App, bool, error)
	// Apps lists every registered serverless app.
	Apps(ctx context.Context) ([]App, error)
	// RegisterApp binds (or rotates) an app's CLI secret and bot.
	RegisterApp(ctx context.Context, appID, secret string, botID int64) error
	// Snapshot returns the deployed state. Unknown apps return ErrAppNotFound.
	Snapshot(ctx context.Context, appID string) (Snapshot, error)
	// Deploy applies a batch, enforcing ExpectedRevision.
	Deploy(ctx context.Context, appID string, in DeployInput) (DeployResult, error)
	// PrepareStatic declares a static version and returns the file blobs still missing.
	PrepareStatic(ctx context.Context, appID string, manifest map[string]StaticFile, config json.RawMessage) (StaticPrepare, error)
	// PutBlob stores one content-addressed static blob, verifying it against hash.
	PutBlob(ctx context.Context, appID, hash, bundle string, data []byte) error
	// StaticBundle returns the deployed site's manifest and config, if any.
	StaticBundle(ctx context.Context, appID string) (StaticBundle, bool, error)
	// StaticBlob returns a stored static blob by content hash.
	StaticBlob(ctx context.Context, appID, hash string) ([]byte, bool, error)
}

// Snapshot is the deployed project state returned by GET /get.
type Snapshot struct {
	Revision         int64             `json:"revision"`
	CanonicalModules map[string]string `json:"canonical_modules"`
	Static           *StaticSite       `json:"static,omitempty"`
}

// StaticBundle is the deployed site's file manifest and serving config, used to
// serve the hosted Mini App front-end.
type StaticBundle struct {
	Site     StaticSite
	Config   json.RawMessage
	Manifest map[string]StaticFile
}

// ErrAppNotFound reports an unknown app id after successful authentication.
var ErrAppNotFound = errors.New("serverless: app not found")

// ErrUnknownModule reports a manifest entry that has neither a changed source nor
// a deployed version to keep.
var ErrUnknownModule = errors.New("serverless: manifest references an unknown module")

// ErrStaticBundleUnavailable reports a blob upload for a bundle that was never
// declared with /static/prepare, or whose prepare window expired.
var ErrStaticBundleUnavailable = errors.New("serverless: static bundle is not prepared")

// ErrHashMismatch reports a static blob whose bytes do not match the declared
// content hash.
var ErrHashMismatch = errors.New("serverless: blob content does not match hash")

// RevisionMismatchError reports a conditional deploy whose expected revision is
// stale, which the CLI surfaces as "run fetch/pull/push --force".
type RevisionMismatchError struct {
	Expected int64
	Current  int64
}

func (e *RevisionMismatchError) Error() string {
	return fmt.Sprintf("serverless: revision mismatch (expected %d, current %d)", e.Expected, e.Current)
}

// ParseToken splits a CLI access token "app<id>:<secret>".
func ParseToken(token string) (appID, secret string, ok bool) {
	appID, secret, found := strings.Cut(token, ":")
	if !found || !validAppID(appID) || secret == "" {
		return "", "", false
	}
	for _, r := range secret {
		if !isSecretRune(r) {
			return "", "", false
		}
	}
	return appID, secret, true
}

func isSecretRune(r rune) bool {
	switch {
	case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-':
		return true
	default:
		return false
	}
}

func validAppID(s string) bool {
	if !strings.HasPrefix(s, "app") || len(s) <= 3 {
		return false
	}
	for _, r := range s[3:] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ValidateModuleName enforces the platform's module-space rules: a root file
// "schema", or a path under lib/ (nested allowed), handlers/ or endpoints/ (flat).
func ValidateModuleName(name string) bool {
	if name == "" || len(name) > 200 {
		return false
	}
	segments := strings.Split(name, "/")
	if len(segments) > 8 {
		return false
	}
	for _, segment := range segments {
		if !validModuleSegment(segment) {
			return false
		}
	}
	switch {
	case name == "schema":
		return true
	case segments[0] == "lib":
		return len(segments) >= 2
	case segments[0] == "handlers" || segments[0] == "endpoints":
		return len(segments) == 2
	default:
		return false
	}
}

func validModuleSegment(segment string) bool {
	if segment == "" {
		return false
	}
	for _, r := range segment {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

// allowedUpdates derives the set of update types a deployed project handles from
// its handler modules (handlers/<type>). It is the "expected" webhook config.
func allowedUpdates(modules map[string]string) []string {
	var out []string
	for name := range modules {
		if !strings.HasPrefix(name, "handlers/") {
			continue
		}
		updateType := strings.TrimPrefix(name, "handlers/")
		if updateType == "" || strings.Contains(updateType, "/") {
			continue
		}
		out = append(out, updateType)
	}
	sort.Strings(out)
	return out
}
