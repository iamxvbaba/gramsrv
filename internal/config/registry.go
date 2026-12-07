// Package config loads and validates telesrv's runtime configuration.
//
// registry.go introduces the compiled-in Config Registry: the single source of
// truth for every setting telesrv reads, its type, its group, its owning
// feature, whether it is a secret, and how a change to it is applied. It is the
// foundation of the Configuration Center (see docs/configuration-center.md).
//
// CFG-001: every key read by internal/config MUST be registered exactly once.
// CFG-002: a duplicate registration MUST fail at package initialization.
package config

import (
	"fmt"
	"sort"
	"sync"
	"time"
)

// Type is the value type of a registry setting. It drives parsing, validation
// and the editor the admin UI renders.
type Type int

const (
	TypeString Type = iota
	TypeInt
	TypeInt64
	TypeBool
	TypeDuration
	TypeEnum
	TypeJSON
	TypeList
)

func (t Type) String() string {
	switch t {
	case TypeString:
		return "string"
	case TypeInt:
		return "int"
	case TypeInt64:
		return "int64"
	case TypeBool:
		return "bool"
	case TypeDuration:
		return "duration"
	case TypeEnum:
		return "enum"
	case TypeJSON:
		return "json"
	case TypeList:
		return "list"
	default:
		return fmt.Sprintf("Type(%d)", int(t))
	}
}

// ReloadClass is how a change to a setting is applied.
type ReloadClass int

const (
	// ReloadHot swaps the snapshot atomically; consumers read the new value on
	// their next access.
	ReloadHot ReloadClass = iota
	// ReloadRebuild swaps the snapshot then rebuilds a resource (pool, client)
	// with the new settings, keeping the old resource until the new one is
	// healthy.
	ReloadRebuild
	// ReloadRestart persists the value but does not apply it; a restart is
	// required. CFG-008: such a setting MUST NOT be silently applied.
	ReloadRestart
)

func (r ReloadClass) String() string {
	switch r {
	case ReloadHot:
		return "hot"
	case ReloadRebuild:
		return "rebuild"
	case ReloadRestart:
		return "restart"
	default:
		return fmt.Sprintf("ReloadClass(%d)", int(r))
	}
}

// Spec is the compiled-in metadata for one setting.
type Spec struct {
	// Key is the TELESRV_* environment key (for example "TELESRV_LISTEN"). It is
	// the stable identifier of the setting.
	Key string
	// Group is the .env.example group title this setting is rendered under.
	Group string
	// Feature is the stable slug of the FeatureSpec that owns this key. CFG-042:
	// every key belongs to exactly one feature.
	Feature string
	// Label is a short i18n key or human label for the setting.
	Label string
	// Description is the i18n key or English help text for the setting.
	Description string
	// Type is the value type.
	Type Type
	// Default is the compiled-in default value. CFG-005: it MUST reproduce the
	// code default exactly.
	Default any
	// Secret marks a value that is Vault-backed in production and redacted in
	// every output path. CFG-004.
	Secret bool
	// Reload is the reload class.
	Reload ReloadClass
	// Required marks a setting that must have a non-zero value in production.
	Required bool
	// Enum lists the accepted values for TypeEnum.
	Enum []string
	// Validate is an optional per-setting validator. It returns nil when the
	// candidate value is acceptable.
	Validate func(any) error
	// Bootstrap marks a setting that may only come from the deployment
	// environment (L0) and MUST NOT be editable in the UI.
	Bootstrap bool
	// EnabledByDefault mirrors .env.example's active/commented state: an
	// "active" line is enabled by default, a commented one is not.
	EnabledByDefault bool
}

var (
	registryMu     sync.Mutex
	registryByKey  = map[string]Spec{}
	registryOrder  []string
	registrySealed bool
)

// register adds one Spec to the registry. It panics on a duplicate key
// (CFG-002) or an obviously malformed Spec, so a mistake fails at package
// initialization rather than at first read.
func register(s Spec) {
	if s.Key == "" {
		panic("config: registry Spec with empty Key")
	}
	if s.Group == "" {
		panic(fmt.Sprintf("config: registry Spec %s has empty Group", s.Key))
	}
	if s.Feature == "" {
		panic(fmt.Sprintf("config: registry Spec %s has empty Feature", s.Key))
	}
	registryMu.Lock()
	defer registryMu.Unlock()
	if registrySealed {
		panic("config: register called after the registry was sealed")
	}
	if _, dup := registryByKey[s.Key]; dup {
		panic(fmt.Sprintf("config: duplicate registry key %s", s.Key))
	}
	s.Default = normalizeDefault(s.Type, s.Default)
	registryByKey[s.Key] = s
	registryOrder = append(registryOrder, s.Key)
}

// normalizeDefault coerces a Spec default into the concrete Go type implied by
// Type. The bootstrap emits untyped constants (for example `0` for a duration
// or `256` for an int64); consumers and the snapshot manager expect typed
// values.
func normalizeDefault(t Type, v any) any {
	switch t {
	case TypeInt64:
		switch n := v.(type) {
		case int:
			return int64(n)
		case int64:
			return n
		}
	case TypeInt:
		switch n := v.(type) {
		case int64:
			return int(n)
		}
	case TypeDuration:
		switch n := v.(type) {
		case int:
			return time.Duration(n)
		case int64:
			return time.Duration(n)
		}
	case TypeList:
		if v == nil {
			return []string(nil)
		}
	}
	return v
}

// seal freezes the registry after all Specs have been registered. It verifies
// per-Spec invariants that need the whole table (for example, Enum on
// TypeEnum).
func seal() {
	registryMu.Lock()
	defer registryMu.Unlock()
	if registrySealed {
		return
	}
	for _, key := range registryOrder {
		s := registryByKey[key]
		if s.Type == TypeEnum && len(s.Enum) == 0 {
			panic(fmt.Sprintf("config: registry Spec %s is TypeEnum but has no Enum values", s.Key))
		}
	}
	registrySealed = true
}

// sealOnce guards sealFeatures so the registry and feature catalog are linked
// exactly once, on the first access, in the running process as well as in tests.
var sealOnce sync.Once

func ensureSealed() { sealOnce.Do(sealFeatures) }

// Registry returns every registered Spec in registration order. The slice is a
// copy; callers may not mutate the registry through it.
func Registry() []Spec {
	ensureSealed()
	registryMu.Lock()
	defer registryMu.Unlock()
	out := make([]Spec, 0, len(registryOrder))
	for _, key := range registryOrder {
		out = append(out, registryByKey[key])
	}
	return out
}

// Lookup returns the Spec for a key.
func Lookup(key string) (Spec, bool) {
	registryMu.Lock()
	defer registryMu.Unlock()
	s, ok := registryByKey[key]
	return s, ok
}

// registeredKeys returns the set of registered keys. Test helper.
func registeredKeys() map[string]struct{} {
	registryMu.Lock()
	defer registryMu.Unlock()
	out := make(map[string]struct{}, len(registryOrder))
	for _, key := range registryOrder {
		out[key] = struct{}{}
	}
	return out
}

// FeatureFor returns the feature slug that owns a registry key, or "" when the
// key is not registered. It lets the persistence layer attribute a
// rollback-derived change to the owning feature (CFG-015).
func FeatureFor(key string) string {
	ensureSealed()
	s, ok := Lookup(key)
	if !ok {
		return ""
	}
	return s.Feature
}

// keysByFeature returns the registry keys owned by a feature, sorted.
func keysByFeature() map[string][]string {
	registryMu.Lock()
	defer registryMu.Unlock()
	out := map[string][]string{}
	for _, key := range registryOrder {
		f := registryByKey[key].Feature
		out[f] = append(out[f], key)
	}
	for f := range out {
		sort.Strings(out[f])
	}
	return out
}
