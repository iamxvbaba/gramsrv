// Package logging builds the runtime zap logger for telesrv.
//
// The logger keeps the historical console output by default, adds a JSON
// mode for log shippers, and a journald mode that drops the process-local
// timestamp because systemd-journald already records one. It also wraps the
// core with two production safeguards:
//
//   - Verbose error payloads (errorVerbose, added by zap for errors that
//     implement fmt.Formatter) are dropped above debug level so a stack trace
//     from a single client disconnect cannot span multiple journal entries.
//   - Repeated warning/error entries with the same level, logger name, caller
//     and message are collapsed inside a configurable window. The next entry
//     after the window carries a "suppressed" count. This keeps a PostgreSQL
//     outage from filling the journal with identical lines from every
//     dispatcher.
package logging

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

const (
	FormatConsole  = "console"
	FormatJSON     = "json"
	FormatJournald = "journald"

	// DefaultDedupWindow is how long repeated warn/error lines are collapsed.
	DefaultDedupWindow = 30 * time.Second

	dedupFieldKey   = "suppressed"
	maxDedupEntries = 4096
)

// dedupVolatileFields are structured field names that change on every retry or
// event (attempt counter, retry delay, timing) and therefore must not split
// otherwise-identical dedup keys. Stable identifying fields such as user_id,
// outbox_id and error text stay in the key.
var dedupVolatileFields = map[string]struct{}{
	"attempt":   {},
	"duration":  {},
	"elapsed":   {},
	"latency":   {},
	"pid":       {},
	"retry_in":  {},
	"time":      {},
	"timestamp": {},
	"took":      {},
	"ts":        {},
}

// Options configures the process logger. Zero values are usable defaults.
type Options struct {
	Format      string
	Level       zapcore.Level
	DedupWindow time.Duration
	Output      zapcore.WriteSyncer
}

// NormalizeFormat validates and canonicalises TELESRV_LOG_FORMAT.
func NormalizeFormat(value string) (string, error) {
	format := strings.ToLower(strings.TrimSpace(value))
	if format == "" {
		return FormatConsole, nil
	}
	switch format {
	case FormatConsole, FormatJSON, FormatJournald:
		return format, nil
	default:
		return "", fmt.Errorf("unsupported log format %q (want console, json or journald)", value)
	}
}

// ParseLevel parses TELESRV_LOG_LEVEL.
func ParseLevel(value string) (zapcore.Level, error) {
	level := zapcore.InfoLevel
	trimmed := strings.ToLower(strings.TrimSpace(value))
	if trimmed == "" {
		return level, nil
	}
	if err := level.UnmarshalText([]byte(trimmed)); err != nil {
		return zapcore.InfoLevel, fmt.Errorf("parse TELESRV_LOG_LEVEL %q: %w", value, err)
	}
	return level, nil
}

// New builds the process logger and its atomic level (for hot reload). The
// caller owns the logger and must Sync it on shutdown. The returned stop
// function is discarded; callers that may replace the logger should use
// NewWithStop so the buffered writer's background goroutine is stopped.
func New(opts Options) (*zap.Logger, zap.AtomicLevel, error) {
	logger, level, _, err := NewWithStop(opts)
	return logger, level, err
}

// NewWithStop is like New but also returns a stop function that flushes and
// terminates the buffered writer (or syncs a caller-supplied output). It is
// safe to call more than once.
func NewWithStop(opts Options) (*zap.Logger, zap.AtomicLevel, func(), error) {
	format, err := NormalizeFormat(opts.Format)
	if err != nil {
		return nil, zap.AtomicLevel{}, nil, err
	}
	output := opts.Output
	stop := func() {}
	if output == nil {
		buffered := &zapcore.BufferedWriteSyncer{
			WS:            zapcore.AddSync(os.Stderr),
			FlushInterval: 500 * time.Millisecond,
		}
		output = buffered
		stop = func() { _ = buffered.Stop() }
	} else {
		stop = func() { _ = output.Sync() }
	}
	encoder := newEncoder(format)
	atomic := zap.NewAtomicLevelAt(opts.Level)
	core := zapcore.NewCore(encoder, output, atomic)
	core = NewVerboseFilterCore(core)
	window := opts.DedupWindow
	if window == 0 {
		window = DefaultDedupWindow
	}
	if window > 0 {
		core = NewDedupCore(core, window, time.Now)
	}
	zapOpts := []zap.Option{
		zap.AddCaller(),
		zap.ErrorOutput(zapcore.AddSync(os.Stderr)),
	}
	if format != FormatJournald {
		// journald entries should stay one line per event; stack traces would
		// be encoded as embedded newlines and split into extra journal entries.
		zapOpts = append(zapOpts, zap.AddStacktrace(zapcore.ErrorLevel))
	}
	logger := zap.New(core, zapOpts...)
	return logger, atomic, stop, nil
}

// journaldLevelEncoder prefixes lines with a syslog priority marker ("<4>WARN")
// so systemd's SyslogLevelPrefix handling stores the correct journal PRIORITY
// and journalctl -p / "gramsrvctl logs --level" work. The encoder still
// appends the textual level for non-systemd readers.
func journaldLevelEncoder(level zapcore.Level, enc zapcore.PrimitiveArrayEncoder) {
	enc.AppendString(fmt.Sprintf("<%d>%s", syslogPriority(level), level.CapitalString()))
}

func syslogPriority(level zapcore.Level) int {
	switch level {
	case zapcore.DebugLevel:
		return 7
	case zapcore.InfoLevel:
		return 6
	case zapcore.WarnLevel:
		return 4
	case zapcore.ErrorLevel, zapcore.DPanicLevel:
		return 3
	case zapcore.PanicLevel, zapcore.FatalLevel:
		return 2
	default:
		return 6
	}
}

func newEncoder(format string) zapcore.Encoder {
	switch format {
	case FormatJSON:
		cfg := zap.NewProductionEncoderConfig()
		cfg.TimeKey = "ts"
		cfg.EncodeTime = zapcore.ISO8601TimeEncoder
		cfg.EncodeLevel = zapcore.LowercaseLevelEncoder
		cfg.EncodeCaller = zapcore.ShortCallerEncoder
		return zapcore.NewJSONEncoder(cfg)
	case FormatJournald:
		cfg := zap.NewDevelopmentEncoderConfig()
		cfg.TimeKey = ""
		cfg.EncodeTime = nil
		cfg.EncodeLevel = journaldLevelEncoder
		cfg.EncodeCaller = zapcore.ShortCallerEncoder
		cfg.ConsoleSeparator = " "
		return zapcore.NewConsoleEncoder(cfg)
	default:
		return zapcore.NewConsoleEncoder(zap.NewDevelopmentEncoderConfig())
	}
}

// NewVerboseFilterCore drops *Verbose error fields above debug level. zap adds
// them for any error implementing fmt.Formatter; they embed multi-line stack
// traces that break one-entry-per-line journal expectations and add noise to
// ordinary INFO/WARN diagnostics.
func NewVerboseFilterCore(core zapcore.Core) zapcore.Core {
	return &verboseFilterCore{core: core}
}

type verboseFilterCore struct {
	core zapcore.Core
}

func (c *verboseFilterCore) Enabled(level zapcore.Level) bool { return c.core.Enabled(level) }

func (c *verboseFilterCore) With(fields []zapcore.Field) zapcore.Core {
	return &verboseFilterCore{core: c.core.With(fields)}
}

func (c *verboseFilterCore) Check(ent zapcore.Entry, ce *zapcore.CheckedEntry) *zapcore.CheckedEntry {
	if c.Enabled(ent.Level) {
		return ce.AddCore(ent, c)
	}
	return ce
}

func (c *verboseFilterCore) Write(ent zapcore.Entry, fields []zapcore.Field) error {
	if ent.Level > zapcore.DebugLevel {
		hasErrorField := false
		for _, field := range fields {
			if field.Type == zapcore.ErrorType {
				hasErrorField = true
				break
			}
		}
		if hasErrorField {
			filtered := make([]zapcore.Field, len(fields))
			for i, field := range fields {
				if field.Type == zapcore.ErrorType {
					// zap expands fmt.Formatter errors into a second "errorVerbose"
					// field at encode time. Convert the field to its one-line
					// Error() text above debug so the verbose stack never appears.
					if err, ok := field.Interface.(error); ok && err != nil {
						filtered[i] = zap.String(field.Key, err.Error())
						continue
					}
				}
				filtered[i] = field
			}
			fields = filtered
		}
	}
	return c.core.Write(ent, fields)
}

func (c *verboseFilterCore) Sync() error { return c.core.Sync() }

// NewDedupCore collapses repeated warning/error entries that share the same
// key within window. The key includes the level, logger name, caller, message
// and all structured fields (including the error text), so distinct per-entity
// failures at one call site are never merged. The first occurrence is emitted
// immediately; the first occurrence after the window is emitted with a
// "suppressed" field carrying how many repeats were dropped. A non-positive
// window disables dedup.
func NewDedupCore(core zapcore.Core, window time.Duration, now func() time.Time) zapcore.Core {
	if window <= 0 {
		return core
	}
	if now == nil {
		now = time.Now
	}
	return &dedupCore{
		core: core,
		state: &dedupState{
			window:  window,
			now:     now,
			entries: make(map[string]dedupEntry),
		},
	}
}

type dedupEntry struct {
	since      time.Time
	suppressed int
}

type dedupState struct {
	window  time.Duration
	now     func() time.Time
	mu      sync.Mutex
	entries map[string]dedupEntry
}

type dedupCore struct {
	core  zapcore.Core
	state *dedupState
}

func (c *dedupCore) Enabled(level zapcore.Level) bool { return c.core.Enabled(level) }

func (c *dedupCore) With(fields []zapcore.Field) zapcore.Core {
	return &dedupCore{core: c.core.With(fields), state: c.state}
}

func (c *dedupCore) Check(ent zapcore.Entry, ce *zapcore.CheckedEntry) *zapcore.CheckedEntry {
	if c.Enabled(ent.Level) {
		return ce.AddCore(ent, c)
	}
	return ce
}

func (c *dedupCore) Write(ent zapcore.Entry, fields []zapcore.Field) error {
	if ent.Level < zapcore.WarnLevel {
		return c.core.Write(ent, fields)
	}
	key := dedupKey(ent, fields)
	state := c.state
	state.mu.Lock()
	now := state.now()
	entry, seen := state.entries[key]
	if seen && now.Sub(entry.since) < state.window {
		entry.suppressed++
		state.entries[key] = entry
		state.mu.Unlock()
		return nil
	}
	suppressed := 0
	if seen {
		suppressed = entry.suppressed
	}
	state.entries[key] = dedupEntry{since: now}
	if len(state.entries) > maxDedupEntries {
		state.pruneLocked(now)
		if len(state.entries) > maxDedupEntries {
			// All entries are still inside the window. Clear the table wholesale
			// instead of rescanning it for every new high-cardinality message;
			// keep the current key so consecutive repeats still collapse.
			clear(state.entries)
			state.entries[key] = dedupEntry{since: now}
		}
	}
	state.mu.Unlock()

	if suppressed > 0 {
		next := make([]zapcore.Field, len(fields), len(fields)+1)
		copy(next, fields)
		fields = append(next, zap.Int(dedupFieldKey, suppressed))
	}
	return c.core.Write(ent, fields)
}

func (s *dedupState) pruneLocked(now time.Time) {
	for key, entry := range s.entries {
		if now.Sub(entry.since) >= s.window {
			delete(s.entries, key)
		}
	}
}

func (c *dedupCore) Sync() error { return c.core.Sync() }

func dedupKey(ent zapcore.Entry, fields []zapcore.Field) string {
	var b strings.Builder
	b.WriteString(ent.Level.String())
	b.WriteByte(0)
	b.WriteString(ent.LoggerName)
	b.WriteByte(0)
	if ent.Caller.Defined {
		b.WriteString(ent.Caller.TrimmedPath())
	}
	b.WriteByte(0)
	b.WriteString(ent.Message)
	for _, field := range fields {
		if _, volatile := dedupVolatileFields[strings.ToLower(field.Key)]; volatile {
			continue
		}
		b.WriteByte(0)
		b.WriteString(field.Key)
		b.WriteByte('=')
		switch field.Type {
		case zapcore.StringType:
			b.WriteString(field.String)
		case zapcore.ErrorType:
			if err, ok := field.Interface.(error); ok && err != nil {
				b.WriteString(err.Error())
			} else {
				b.WriteString("<nil>")
			}
		default:
			fmt.Fprint(&b, field.Interface)
		}
	}
	return b.String()
}
