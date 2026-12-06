package serverless

import "context"

// LogEntry is one console.* line captured during a run. The keys match the
// official CLI's log format: _ is the level, t is seconds since the run started,
// m is the message, and o is an optional "module:line" origin.
type LogEntry struct {
	Level     string  `json:"_"`
	Time      float64 `json:"t"`
	Message   string  `json:"m"`
	Origin    string  `json:"o,omitempty"`
	Truncated bool    `json:"-"`
}

// RunResult is the success payload of POST /run. Keys match the official CLI's
// run reader: log, result and time (seconds).
type RunResult struct {
	Log    []LogEntry `json:"log"`
	Result any        `json:"result"`
	Time   float64    `json:"time"`
}

// Engine executes project modules. The interface exists so the stub used while
// the sandboxed V8 runtime is being built can be replaced without touching the
// management API.
type Engine interface {
	Run(ctx context.Context, app App, module string, sources map[string]string, args, runCtx any) (RunResult, error)
}

// StubEngine accepts a run request and returns without executing JavaScript. It
// keeps the full deploy/run round-trip exercisable by the official CLI before the
// V8 runtime lands, and says so in the captured logs.
type StubEngine struct{}

// NewStubEngine returns the default engine used until the sandboxed runtime is
// wired in.
func NewStubEngine() *StubEngine { return &StubEngine{} }

// Run implements Engine.
func (StubEngine) Run(_ context.Context, _ App, module string, _ map[string]string, args, runCtx any) (RunResult, error) {
	return RunResult{
		Log: []LogEntry{{
			Level:   "wrn",
			Message: "serverless: the JavaScript runtime is not installed; run did not execute the module",
			Origin:  module,
		}},
		Result: map[string]any{
			"stub":   true,
			"module": module,
			"args":   args,
			"ctx":    runCtx,
		},
		Time: 0,
	}, nil
}
