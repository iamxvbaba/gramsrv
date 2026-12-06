package serverless

import (
	"context"
	"encoding/json"
	"errors"
)

// Host is the Go side of the runtime SDK bridge. While a module runs, sdk.api,
// sdk.fetch and sdk.db route their calls back here.
type Host interface {
	// APICall proxies one Bot API method; params is the JSON object of arguments.
	APICall(ctx context.Context, app App, method string, params json.RawMessage) (json.RawMessage, error)
	// Fetch proxies one outbound HTTP request.
	Fetch(ctx context.Context, app App, url string, init json.RawMessage) (json.RawMessage, error)
	// DBCall proxies one database operation.
	DBCall(ctx context.Context, app App, payload json.RawMessage) (json.RawMessage, error)
}

// UnavailableHost fails every SDK call. It is the default until the Bot API
// proxy, egress and per-bot database phases are wired in.
type UnavailableHost struct{}

// ErrHostUnavailable reports an SDK call made before its backing service exists.
var ErrHostUnavailable = errors.New("serverless: SDK host is not available")

func (UnavailableHost) APICall(context.Context, App, string, json.RawMessage) (json.RawMessage, error) {
	return nil, ErrHostUnavailable
}

func (UnavailableHost) Fetch(context.Context, App, string, json.RawMessage) (json.RawMessage, error) {
	return nil, ErrHostUnavailable
}

func (UnavailableHost) DBCall(context.Context, App, json.RawMessage) (json.RawMessage, error) {
	return nil, ErrHostUnavailable
}
