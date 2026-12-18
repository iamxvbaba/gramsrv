package config

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

//go:generate go run ./cmd/genenv

// envExampleHeader is the fixed preamble of the generated .env.example.
const envExampleHeader = `# Optional local config file for telesrv.
# Copy to .env for local development. Do not commit real tokens or passwords.
#
# GENERATED FILE -- do not edit by hand. It is produced from the Config
# Registry (` + "`go generate ./internal/config`" + `). Add or change a setting
# in internal/config/registry_specs.go instead.
#
# Complete reference: docs/configuration.en.md
`

// envExampleOverrides are the few values that differ between the code default
// and the copy-paste local-development .env.example. The bundled example uses
// the fixed development OTP provider, so its listener must be loopback and the
// explicit development-auth opt-in must be active for `cp .env.example .env` to
// start. The code defaults stay fail-closed (0.0.0.0 listener with development
// auth refused until explicitly opted in on loopback).
var envExampleOverrides = map[string]struct {
	value   string
	enabled bool
}{
	"TELESRV_LISTEN": {value: "127.0.0.1:2398", enabled: true},
	"TELESRV_ALLOW_INSECURE_DEVELOPMENT_AUTH": {value: "true", enabled: true},
}

// FormatDefault renders a Spec's default as .env text. Secrets render empty and
// multi-line templates render empty (they are not representable in .env); the
// registry still carries the real default for the effective value.
func FormatDefault(s Spec) string { return formatSpecValue(s) }

// GenerateEnvExample renders .env.example from the registry. CFG-006: the
// committed file MUST equal this output, and CI fails when it drifts.
func GenerateEnvExample() string {
	var b strings.Builder
	b.WriteString(envExampleHeader)

	byGroup := map[string][]Spec{}
	var groupOrder []string
	seen := map[string]bool{}
	for _, s := range Registry() {
		if !seen[s.Group] {
			seen[s.Group] = true
			groupOrder = append(groupOrder, s.Group)
		}
		byGroup[s.Group] = append(byGroup[s.Group], s)
	}

	for _, g := range orderGroups(groupOrder) {
		b.WriteString("\n")
		fmt.Fprintf(&b, "## %s -- %s\n\n", g, envGroupDescriptions[g])
		for _, s := range byGroup[g] {
			if s.Description != "" {
				fmt.Fprintf(&b, "# %s\n", s.Description)
			}
			line := s.Key + "=" + formatSpecValue(s)
			enabled := s.EnabledByDefault
			if override, ok := envExampleOverrides[s.Key]; ok {
				line = s.Key + "=" + override.value
				enabled = override.enabled
			}
			if !enabled {
				line = "# " + line
			}
			b.WriteString(line + "\n")
		}
		if extra := envGroupExtras[g]; extra != "" {
			b.WriteString(extra)
		}
	}
	return b.String()
}

// orderGroups puts the declared groups first (envGroupOrder), then any group
// the registry uses that the order list does not mention, in registry order.
func orderGroups(present []string) []string {
	inPresent := map[string]bool{}
	for _, g := range present {
		inPresent[g] = true
	}
	var out []string
	used := map[string]bool{}
	for _, g := range envGroupOrder {
		if inPresent[g] {
			out = append(out, g)
			used[g] = true
		}
	}
	for _, g := range present {
		if !used[g] {
			out = append(out, g)
		}
	}
	return out
}

// formatSpecValue renders a Spec's default as the .env text. Secret defaults
// are always empty (CFG-029: a secret value never appears in an output path).
func formatSpecValue(s Spec) string {
	if s.Secret {
		return ""
	}
	return formatValueText(s.Type, s.Default)
}

// FormatValue renders an arbitrary typed value as its canonical .env text (no
// redaction). Used by the registry parity test.
func FormatValue(s Spec, v any) string {
	return formatValueText(s.Type, v)
}

func formatValueText(t Type, v any) string {
	switch t {
	case TypeBool:
		if b, ok := v.(bool); ok && b {
			return "true"
		}
		return "false"
	case TypeInt:
		return strconv.Itoa(toInt(v))
	case TypeInt64:
		return strconv.FormatInt(toInt64(v), 10)
	case TypeDuration:
		if d, ok := v.(time.Duration); ok {
			return d.String()
		}
		return "0s"
	case TypeList:
		if list, ok := v.([]string); ok {
			return strings.Join(list, ",")
		}
		return ""
	default:
		text := fmt.Sprint(v)
		if text == "<nil>" {
			return ""
		}
		// A multi-line default cannot be represented as a single .env value;
		// the template leaves it empty and the built-in default stands. (The
		// registry still carries the real default for the effective value.)
		if strings.ContainsAny(text, "\n\r") {
			return ""
		}
		return quoteEnvValue(text)
	}
}

// quoteEnvValue wraps a value in double quotes when it contains whitespace or
// leading punctuation the parser would otherwise mangle.
func quoteEnvValue(v string) string {
	if v == "" {
		return ""
	}
	if strings.ContainsAny(v, " \t\"#") || strings.HasPrefix(v, "'") {
		v = strings.ReplaceAll(v, "\\", "\\\\")
		v = strings.ReplaceAll(v, "\"", "\\\"")
		return "\"" + v + "\""
	}
	return v
}

func toInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	default:
		return 0
	}
}

func toInt64(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	default:
		return 0
	}
}

// sortedGroups is a test helper.
func sortedGroups(specs []Spec) []string {
	set := map[string]bool{}
	for _, s := range specs {
		set[s.Group] = true
	}
	out := make([]string, 0, len(set))
	for g := range set {
		out = append(out, g)
	}
	sort.Strings(out)
	return out
}
