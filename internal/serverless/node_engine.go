package serverless

import (
	"bufio"
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	"go.uber.org/zap"
)

//go:embed worker/worker.mjs
var workerFS embed.FS

const workerScriptPath = "worker/worker.mjs"

// NodeEngineConfig configures the isolated-vm runtime.
type NodeEngineConfig struct {
	// NodePath is the Node.js executable; empty means "node" on PATH.
	NodePath string
	// RuntimeRoot is a directory whose node_modules contains isolated-vm.
	RuntimeRoot string
	// WorkerPath overrides the embedded worker script; empty extracts it to a
	// temporary file at startup.
	WorkerPath string
	// Host handles SDK calls from the isolate; nil means UnavailableHost.
	Host Host
	// Logger is optional.
	Logger *zap.Logger
	// MemoryMB is the per-isolate memory cap. Zero means 128.
	MemoryMB int
	// Timeout bounds one run. Zero means 10s.
	Timeout time.Duration
}

// NodeEngine executes modules in isolated V8 isolates via a Node child process
// running the embedded worker, which resolves the SDK calls back through Host.
// One run runs at a time per engine.
type NodeEngine struct {
	nodePath    string
	runtimeRoot string
	workerPath  string
	tempWorker  bool
	host        Host
	logger      *zap.Logger
	memoryMB    int
	timeout     time.Duration
	slots       chan struct{}
}

const (
	nodeEngineMaxConcurrentRuns = 4
	// maxWorkerFrameBytes bounds one newline-delimited JSON frame on the
	// worker<->host channel so a tenant isolate cannot make the host allocate
	// an unbounded frame.
	maxWorkerFrameBytes = 4 << 20
)

func (e *NodeEngine) acquireRunSlot(ctx context.Context) error {
	if e.slots == nil {
		return nil
	}
	select {
	case e.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *NodeEngine) releaseRunSlot() {
	if e.slots != nil {
		select {
		case <-e.slots:
		default:
		}
	}
}

// NewNodeEngine validates the Node toolchain and prepares the worker script.
func NewNodeEngine(cfg NodeEngineConfig) (*NodeEngine, error) {
	if cfg.NodePath == "" {
		cfg.NodePath = "node"
	}
	nodePath, err := exec.LookPath(cfg.NodePath)
	if err != nil {
		return nil, fmt.Errorf("serverless: node executable not found: %w", err)
	}
	if cfg.Logger == nil {
		cfg.Logger = zap.NewNop()
	}
	if cfg.Host == nil {
		cfg.Host = UnavailableHost{}
	}
	if cfg.MemoryMB <= 0 {
		cfg.MemoryMB = 128
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}

	e := &NodeEngine{
		nodePath:    nodePath,
		runtimeRoot: cfg.RuntimeRoot,
		workerPath:  cfg.WorkerPath,
		host:        cfg.Host,
		logger:      cfg.Logger,
		memoryMB:    cfg.MemoryMB,
		timeout:     cfg.Timeout,
		slots:       make(chan struct{}, nodeEngineMaxConcurrentRuns),
	}
	if e.workerPath == "" {
		path, err := extractWorker()
		if err != nil {
			return nil, err
		}
		e.workerPath = path
		e.tempWorker = true
	}
	return e, nil
}

// Close removes the extracted worker script, if any.
func (e *NodeEngine) Close() error {
	if e.tempWorker && e.workerPath != "" {
		return os.Remove(e.workerPath)
	}
	return nil
}

func extractWorker() (string, error) {
	data, err := workerFS.ReadFile(workerScriptPath)
	if err != nil {
		return "", fmt.Errorf("serverless: read embedded worker: %w", err)
	}
	file, err := os.CreateTemp("", "tgcloud-worker-*.mjs")
	if err != nil {
		return "", fmt.Errorf("serverless: create worker file: %w", err)
	}
	name := file.Name()
	if _, err := file.Write(data); err != nil {
		file.Close()
		os.Remove(name)
		return "", fmt.Errorf("serverless: write worker file: %w", err)
	}
	if err := file.Close(); err != nil {
		os.Remove(name)
		return "", err
	}
	return name, nil
}

// Run implements Engine.
func (e *NodeEngine) Run(ctx context.Context, app App, module string, sources map[string]string, args, runCtx any) (RunResult, error) {
	bundle, err := Bundle(module, sources)
	if err != nil {
		return RunResult{}, err
	}

	timeoutCtx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	if err := e.acquireRunSlot(timeoutCtx); err != nil {
		return RunResult{}, err
	}
	defer e.releaseRunSlot()

	cmd := exec.Command(e.nodePath, "--no-node-snapshot", e.workerPath)
	cmd.Env = workerEnv(e.runtimeRoot)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return RunResult{}, fmt.Errorf("serverless: runtime stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return RunResult{}, fmt.Errorf("serverless: runtime stdout: %w", err)
	}
	stderr := &limitedBuffer{limit: 8 << 10}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return RunResult{}, fmt.Errorf("serverless: start runtime: %w", err)
	}
	processDone := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(processDone)
	}()
	// A runaway handler (e.g. an await loop) never produces a result; kill the
	// worker when the run deadline passes so the read loop returns.
	go func() {
		select {
		case <-timeoutCtx.Done():
			_ = cmd.Process.Kill()
		case <-processDone:
		}
	}()
	defer func() {
		_ = cmd.Process.Kill()
		<-processDone
	}()

	var writeMu sync.Mutex
	encoder := json.NewEncoder(stdin)
	write := func(value any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return encoder.Encode(value)
	}

	result, err := e.runLoop(timeoutCtx, stdout, write, app, bundle, args, runCtx)
	if err != nil && errors.Is(err, io.EOF) {
		return RunResult{}, fmt.Errorf("serverless: runtime exited unexpectedly: %s", stderr.String())
	}
	return result, err
}

func (e *NodeEngine) runLoop(ctx context.Context, stdout io.Reader, write func(any) error, app App, bundle string, args, runCtx any) (RunResult, error) {
	const runID = 1
	if err := write(map[string]any{
		"id":         runID,
		"type":       "run",
		"bundle":     bundle,
		"args":       args,
		"ctx":        runCtx,
		"memory_mb":  e.memoryMB,
		"timeout_ms": e.timeout.Milliseconds(),
	}); err != nil {
		return RunResult{}, fmt.Errorf("serverless: write run request: %w", err)
	}

	reader := bufio.NewReaderSize(stdout, 64<<10)
	for {
		line, err := readWorkerJSONFrame(reader, maxWorkerFrameBytes)
		if err != nil {
			return RunResult{}, err
		}
		var msg nodeMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			return RunResult{}, err
		}
		switch msg.Type {
		case "hostcall":
			// Serialize host calls inside one run: the worker is already blocked
			// waiting for this reply, and spawning a goroutine per message lets a
			// handler queue unbounded work in the host process.
			payload, callErr := e.handleHost(ctx, app, msg)
			response := map[string]any{"type": "hostresult", "call": msg.Call, "ok": callErr == nil}
			if callErr != nil {
				response["error"] = callErr.Error()
			} else if len(payload) > 0 {
				response["payload"] = payload
			} else {
				response["payload"] = nil
			}
			if err := write(response); err != nil {
				return RunResult{}, err
			}
		default:
			if msg.ID != runID {
				continue
			}
			var value any
			if len(msg.Result) > 0 {
				_ = json.Unmarshal(msg.Result, &value)
			}
			if !msg.OK {
				message := "script error"
				if msg.Error != nil && msg.Error.Message != "" {
					message = msg.Error.Message
				}
				return RunResult{Log: msg.Log, Time: msg.Time}, errors.New(message)
			}
			return RunResult{Log: msg.Log, Result: value, Time: msg.Time}, nil
		}
	}
}

// readWorkerJSONFrame reads one newline-delimited JSON value with a hard frame
// cap, rejecting an oversized line before it can accumulate in host memory.
func readWorkerJSONFrame(r *bufio.Reader, maxBytes int) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, errors.New("invalid worker frame limit")
	}
	var line []byte
	for {
		part, err := r.ReadSlice('\n')
		if len(line)+len(part) > maxBytes {
			return nil, fmt.Errorf("serverless: worker frame exceeds %d bytes", maxBytes)
		}
		line = append(line, part...)
		if err == nil {
			if len(bytes.TrimSpace(line)) == 0 {
				line = line[:0]
				continue
			}
			return line, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			if len(bytes.TrimSpace(line)) == 0 {
				return nil, io.EOF
			}
			return line, nil
		}
		return nil, err
	}
}

func (e *NodeEngine) handleHost(ctx context.Context, app App, msg nodeMessage) (json.RawMessage, error) {
	switch msg.Name {
	case "api":
		var call struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(msg.Payload, &call); err != nil {
			return nil, fmt.Errorf("malformed api call: %w", err)
		}
		return e.host.APICall(ctx, app, call.Method, call.Params)
	case "fetch":
		var call struct {
			URL  string          `json:"url"`
			Init json.RawMessage `json:"init"`
		}
		if err := json.Unmarshal(msg.Payload, &call); err != nil {
			return nil, fmt.Errorf("malformed fetch call: %w", err)
		}
		return e.host.Fetch(ctx, app, call.URL, call.Init)
	case "db":
		return e.host.DBCall(ctx, app, msg.Payload)
	default:
		return nil, fmt.Errorf("unknown host call %q", msg.Name)
	}
}

type nodeMessage struct {
	ID      int             `json:"id"`
	Type    string          `json:"type"`
	Call    int64           `json:"call"`
	Name    string          `json:"name"`
	Payload json.RawMessage `json:"payload"`
	OK      bool            `json:"ok"`
	Log     []LogEntry      `json:"log"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Message string `json:"message"`
	} `json:"error"`
	Time float64 `json:"time"`
}

// SchemaEngine is implemented by engines that can evaluate schema.js into a
// SchemaDescriptor, which the management API diffs for migrations.
type SchemaEngine interface {
	Schema(ctx context.Context, app App, sources map[string]string) (SchemaDescriptor, error)
}

var _ SchemaEngine = (*NodeEngine)(nil)

type schemaMessage struct {
	ID     int           `json:"id"`
	Type   string        `json:"type"`
	OK     bool          `json:"ok"`
	Tables []SchemaTable `json:"tables"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Schema evaluates schema.js in an isolate and returns the declared tables. It
// is a no-op when the project has no schema module.
func (e *NodeEngine) Schema(ctx context.Context, _ App, sources map[string]string) (SchemaDescriptor, error) {
	if _, ok := sources["schema"]; !ok {
		return SchemaDescriptor{}, nil
	}
	bundle, err := Bundle("schema", sources)
	if err != nil {
		return SchemaDescriptor{}, err
	}

	timeoutCtx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	if err := e.acquireRunSlot(timeoutCtx); err != nil {
		return SchemaDescriptor{}, err
	}
	defer e.releaseRunSlot()

	cmd := exec.Command(e.nodePath, "--no-node-snapshot", e.workerPath)
	cmd.Env = workerEnv(e.runtimeRoot)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return SchemaDescriptor{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return SchemaDescriptor{}, err
	}
	stderr := &limitedBuffer{limit: 8 << 10}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return SchemaDescriptor{}, fmt.Errorf("serverless: start runtime: %w", err)
	}
	processDone := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(processDone)
	}()
	go func() {
		select {
		case <-timeoutCtx.Done():
			_ = cmd.Process.Kill()
		case <-processDone:
		}
	}()
	defer func() {
		_ = cmd.Process.Kill()
		<-processDone
	}()

	if err := json.NewEncoder(stdin).Encode(map[string]any{
		"id":         1,
		"type":       "schema",
		"bundle":     bundle,
		"memory_mb":  64,
		"timeout_ms": e.timeout.Milliseconds(),
	}); err != nil {
		return SchemaDescriptor{}, err
	}

	reader := bufio.NewReaderSize(stdout, 64<<10)
	for {
		line, err := readWorkerJSONFrame(reader, maxWorkerFrameBytes)
		if err != nil {
			if errors.Is(err, io.EOF) && timeoutCtx.Err() != nil {
				return SchemaDescriptor{}, timeoutCtx.Err()
			}
			return SchemaDescriptor{}, fmt.Errorf("serverless: schema runtime: %w: %s", err, stderr.String())
		}
		var msg schemaMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			return SchemaDescriptor{}, fmt.Errorf("serverless: schema runtime: %w: %s", err, stderr.String())
		}
		if msg.Type != "" && msg.Type != "schema" {
			continue
		}
		if !msg.OK {
			message := "schema evaluation failed"
			if msg.Error != nil && msg.Error.Message != "" {
				message = msg.Error.Message
			}
			return SchemaDescriptor{}, errors.New(message)
		}
		return SchemaDescriptor{Tables: msg.Tables}, nil
	}
}

// workerEnv is the minimal environment passed to the runtime child. The child
// executes untrusted bot JavaScript, so it must not inherit the server's
// TELESRV_* secrets (Bot API tokens, Postgres DSN, OIDC keys).
func workerEnv(runtimeRoot string) []string {
	env := make([]string, 0, 10)
	for _, key := range []string{"PATH", "HOME", "USERPROFILE", "TMPDIR", "TEMP", "TMP", "LANG", "SYSTEMROOT", "WINDIR", "COMSPEC"} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	if runtimeRoot != "" {
		env = append(env, "TGCLOUD_RUNTIME_ROOT="+runtimeRoot)
	}
	return env
}

// limitedBuffer is a concurrency-safe byte buffer capped at limit; excess writes
// are dropped so a noisy child cannot exhaust memory.
type limitedBuffer struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if remaining := b.limit - b.buf.Len(); remaining > 0 {
		if len(p) > remaining {
			b.buf.Write(p[:remaining])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
