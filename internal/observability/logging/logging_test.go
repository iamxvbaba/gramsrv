package logging

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

func newTestLogger(t *testing.T, format string, level zapcore.Level, window time.Duration) (*zap.Logger, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	logger, _, err := New(Options{
		Format:      format,
		Level:       level,
		DedupWindow: window,
		Output:      zapcore.AddSync(&buf),
	})
	if err != nil {
		t.Fatalf("New(%s): %v", format, err)
	}
	return logger, &buf
}

func TestNormalizeFormat(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"", FormatConsole},
		{"console", FormatConsole},
		{"JSON", FormatJSON},
		{" journald ", FormatJournald},
	} {
		got, err := NormalizeFormat(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("NormalizeFormat(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
	if _, err := NormalizeFormat("logfmt"); err == nil {
		t.Fatal("NormalizeFormat accepted unsupported format")
	}
}

func TestFormats(t *testing.T) {
	t.Run("console", func(t *testing.T) {
		logger, buf := newTestLogger(t, FormatConsole, zapcore.InfoLevel, -1)
		logger.Info("hello console")
		out := buf.String()
		if !strings.Contains(out, "hello console") || !strings.Contains(out, "INFO") {
			t.Fatalf("unexpected console output %q", out)
		}
		if strings.HasPrefix(strings.TrimSpace(out), "{") {
			t.Fatalf("console output must not be JSON: %q", out)
		}
	})
	t.Run("json", func(t *testing.T) {
		logger, buf := newTestLogger(t, FormatJSON, zapcore.InfoLevel, -1)
		logger.Info("hello json", zap.String("k", "v"))
		var entry map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(buf.String())), &entry); err != nil {
			t.Fatalf("json output: %v (%q)", err, buf.String())
		}
		if entry["msg"] != "hello json" || entry["level"] != "info" || entry["k"] != "v" {
			t.Fatalf("unexpected json entry: %#v", entry)
		}
		if _, ok := entry["ts"]; !ok {
			t.Fatalf("json entry lacks ts: %#v", entry)
		}
	})
	t.Run("journald", func(t *testing.T) {
		logger, buf := newTestLogger(t, FormatJournald, zapcore.InfoLevel, -1)
		logger.Info("hello journald", zap.String("k", "v"))
		out := strings.TrimSpace(buf.String())
		if strings.Contains(out, "2026-") || strings.Contains(out, "T14:") {
			t.Fatalf("journald output must not carry a process timestamp: %q", out)
		}
		if !strings.HasPrefix(out, "<6>INFO ") {
			t.Fatalf("journald output should start with syslog priority + level: %q", out)
		}
		if !strings.Contains(out, "hello journald") || !strings.Contains(out, `"k"`) || !strings.Contains(out, `"v"`) {
			t.Fatalf("unexpected journald output %q", out)
		}
	})
}

func TestJournaldLevelsUseSyslogPriorityPrefix(t *testing.T) {
	logger, buf := newTestLogger(t, FormatJournald, zapcore.DebugLevel, -1)
	logger.Debug("d")
	logger.Info("i")
	logger.Warn("w")
	logger.Error("e")
	lines := nonEmptyLines(buf.String())
	if len(lines) != 4 {
		t.Fatalf("lines = %d, want 4: %q", len(lines), buf.String())
	}
	for i, want := range []string{"<7>DEBUG ", "<6>INFO ", "<4>WARN ", "<3>ERROR "} {
		if !strings.HasPrefix(lines[i], want) {
			t.Fatalf("line %d = %q, want prefix %q", i, lines[i], want)
		}
	}
	// Error entries in journald format must stay on one line (no stacktrace).
	if strings.Contains(lines[3], "\n") {
		t.Fatalf("error line contains newline: %q", lines[3])
	}
}

type verboseError struct{ msg string }

func (e verboseError) Error() string { return e.msg }

func (e verboseError) Format(s fmt.State, verb rune) {
	if s.Flag('+') {
		fmt.Fprintf(s, "%s\nstack: internal/example.go:42", e.msg)
		return
	}
	fmt.Fprint(s, e.msg)
}

func TestVerboseErrorFilteredAboveDebug(t *testing.T) {
	logger, buf := newTestLogger(t, FormatJSON, zapcore.InfoLevel, -1)
	logger.Info("failed", zap.Error(verboseError{msg: "boom"}))
	out := buf.String()
	if strings.Contains(out, "errorVerbose") || strings.Contains(out, "stack:") {
		t.Fatalf("verbose error field leaked into info output: %q", out)
	}
	if !strings.Contains(out, `"error":"boom"`) {
		t.Fatalf("basic error missing: %q", out)
	}

	debugLogger, debugBuf := newTestLogger(t, FormatJSON, zapcore.DebugLevel, -1)
	debugLogger.Debug("failed", zap.Error(verboseError{msg: "boom"}))
	if !strings.Contains(debugBuf.String(), "errorVerbose") {
		t.Fatalf("verbose error field missing at debug level: %q", debugBuf.String())
	}
}

func TestDedupCoreCollapsesRepeatedWarnings(t *testing.T) {
	now := time.Unix(1000, 0)
	clock := func() time.Time { return now }
	var buf bytes.Buffer
	base := zapcore.NewCore(zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig()), zapcore.AddSync(&buf), zapcore.DebugLevel)
	core := NewDedupCore(base, 30*time.Second, clock)
	logger := zap.New(core)

	for i := 0; i < 5; i++ {
		logger.Warn("claim dispatch outbox", zap.String("error", "connection refused"))
		now = now.Add(time.Second)
	}
	lines := nonEmptyLines(buf.String())
	if len(lines) != 1 {
		t.Fatalf("emitted %d lines in window, want 1: %q", len(lines), buf.String())
	}

	// Different message is not collapsed.
	logger.Warn("another warning")
	lines = nonEmptyLines(buf.String())
	if len(lines) != 2 {
		t.Fatalf("different message was collapsed: %q", buf.String())
	}

	// After the window the next occurrence goes through with the suppressed count.
	now = now.Add(30 * time.Second)
	logger.Warn("claim dispatch outbox", zap.String("error", "connection refused"))
	lines = nonEmptyLines(buf.String())
	if len(lines) != 3 {
		t.Fatalf("post-window line missing: %q", buf.String())
	}
	var entry map[string]any
	if err := json.Unmarshal([]byte(lines[2]), &entry); err != nil {
		t.Fatalf("parse post-window line: %v", err)
	}
	if entry["suppressed"] != float64(4) {
		t.Fatalf("suppressed = %v, want 4 (line %q)", entry["suppressed"], lines[2])
	}
}

func TestDedupCoreBoundsHighCardinalityMap(t *testing.T) {
	now := time.Unix(1000, 0)
	var buf bytes.Buffer
	base := zapcore.NewCore(zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig()), zapcore.AddSync(&buf), zapcore.DebugLevel)
	core := NewDedupCore(base, 30*time.Second, func() time.Time { return now }).(*dedupCore)
	logger := zap.New(core)
	for i := 0; i < maxDedupEntries+64; i++ {
		logger.Warn(fmt.Sprintf("distinct warning %d", i))
	}
	core.state.mu.Lock()
	size := len(core.state.entries)
	core.state.mu.Unlock()
	if size > maxDedupEntries {
		t.Fatalf("dedup map size = %d, want <= %d", size, maxDedupEntries)
	}
	if buf.Len() == 0 {
		t.Fatal("expected warnings to be emitted")
	}
}

func TestDedupCoreIgnoresVolatileFields(t *testing.T) {
	now := time.Unix(1000, 0)
	var buf bytes.Buffer
	base := zapcore.NewCore(zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig()), zapcore.AddSync(&buf), zapcore.DebugLevel)
	logger := zap.New(NewDedupCore(base, 30*time.Second, func() time.Time { return now }))
	for i := 1; i <= 3; i++ {
		logger.Warn("dependency not ready; retrying",
			zap.String("dependency", "postgres"),
			zap.Int("attempt", i),
			zap.Duration("retry_in", 2*time.Second),
			zap.String("error", "connection refused"))
	}
	if got := len(nonEmptyLines(buf.String())); got != 1 {
		t.Fatalf("retry warnings emitted %d lines, want 1: %q", got, buf.String())
	}
}

func TestDedupCoreKeepsDistinctFields(t *testing.T) {
	now := time.Unix(1000, 0)
	var buf bytes.Buffer
	base := zapcore.NewCore(zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig()), zapcore.AddSync(&buf), zapcore.DebugLevel)
	logger := zap.New(NewDedupCore(base, 30*time.Second, func() time.Time { return now }))
	logger.Warn("per-entity failure", zap.Int64("user_id", 1), zap.Error(fmt.Errorf("boom 1")))
	logger.Warn("per-entity failure", zap.Int64("user_id", 2), zap.Error(fmt.Errorf("boom 2")))
	logger.Warn("per-entity failure", zap.Int64("user_id", 1), zap.Error(fmt.Errorf("boom 1")))
	lines := nonEmptyLines(buf.String())
	if len(lines) != 2 {
		t.Fatalf("emitted %d lines, want 2 (distinct entities kept, exact repeat collapsed): %q", len(lines), buf.String())
	}
	if !strings.Contains(lines[0], `"user_id":1`) || !strings.Contains(lines[1], `"user_id":2`) {
		t.Fatalf("unexpected lines: %q", buf.String())
	}
}

func TestDedupCoreLeavesInfoAlone(t *testing.T) {
	now := time.Unix(1000, 0)
	var buf bytes.Buffer
	base := zapcore.NewCore(zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig()), zapcore.AddSync(&buf), zapcore.DebugLevel)
	logger := zap.New(NewDedupCore(base, 30*time.Second, func() time.Time { return now }))
	for i := 0; i < 3; i++ {
		logger.Info("info line")
	}
	if got := len(nonEmptyLines(buf.String())); got != 3 {
		t.Fatalf("info lines = %d, want 3", got)
	}
}

func nonEmptyLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}
