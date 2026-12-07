package config

import "sync"

// overrides.go lets the loader apply persisted, non-secret overrides (the
// Configuration Center's L1 layer) on top of the process environment and .env,
// so a value saved in the UI takes effect on the next start (the Restart
// contract) and a candidate can be validated against the whole configuration
// before it is persisted (spec 4.4).
//
// Precedence after this change: process environment > overrides > .env >
// registry default. Bootstrap/secrets are never delivered this way.

var (
	overrideMu     sync.RWMutex
	overrideValues map[string]string
	// overrideLoadMu serialises LoadWithOverrides so two concurrent candidates
	// cannot clobber the shared override map mid-load.
	overrideLoadMu sync.Mutex
)

func persistentOverride(key string) (string, bool) {
	overrideMu.RLock()
	v, ok := overrideValues[key]
	overrideMu.RUnlock()
	return v, ok
}

// LoadWithOverrides loads configuration with the given non-secret overrides
// layered between the process environment and the .env file. It is not safe to
// call concurrently with itself; it is used at startup and on the single
// apply/validate path.
//
// NOTE: the override set is process-global for the duration of the call, so a
// plain Load() running on another goroutine could observe a candidate mid-
// validation. Callers that validate candidates (the admin) therefore route
// every load through this function so they serialise on overrideLoadMu; the
// startup Load() is single-threaded.
func LoadWithOverrides(overrides map[string]string) (Config, error) {
	overrideLoadMu.Lock()
	defer overrideLoadMu.Unlock()
	overrideMu.Lock()
	prev := overrideValues
	overrideValues = overrides
	overrideMu.Unlock()
	defer func() {
		overrideMu.Lock()
		overrideValues = prev
		overrideMu.Unlock()
	}()
	return Load()
}

// ValidateOverrides runs the whole-config loader with the overrides applied and
// returns its validation error. A candidate that violates a cross-cutting rule
// (for example serverless without a public-link listener, or an invalid TON
// combination) is rejected here before it is written.
func ValidateOverrides(overrides map[string]string) error {
	_, err := LoadWithOverrides(overrides)
	return err
}
