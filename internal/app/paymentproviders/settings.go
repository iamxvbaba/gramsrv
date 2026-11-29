package paymentproviders

import (
	"strconv"
	"strings"
)

func parseIntDefault(raw string, def int) (int, error) {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return def, err
	}
	return value, nil
}

// Settings is one provider's configuration, keyed by the lowercased suffix of
// its TELESRV_PAYMENT_<NAME>_<FIELD> environment variables (for example
// "api_key", "merchant_id", "base_url"). Every accessor is tolerant of an
// absent key so a factory can probe for the credentials it requires.
type Settings map[string]string

func (s Settings) get(key string) string {
	return strings.TrimSpace(s[strings.ToLower(key)])
}

// first returns the first non-empty of the given keys.
func (s Settings) first(keys ...string) string {
	for _, key := range keys {
		if value := s.get(key); value != "" {
			return value
		}
	}
	return ""
}

func (s Settings) int(key string, def int) int {
	raw := s.get(key)
	if raw == "" {
		return def
	}
	value, err := parseIntDefault(raw, def)
	if err != nil {
		return def
	}
	return value
}

func (s Settings) bool(key string) bool {
	switch strings.ToLower(s.get(key)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// list splits a comma-separated setting into trimmed, non-empty entries.
func (s Settings) list(key string) []string {
	raw := s.get(key)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// intList splits a comma-separated setting into integers, skipping non-numeric
// entries rather than failing the whole list.
func (s Settings) intList(key string) []int {
	parts := s.list(key)
	out := make([]int, 0, len(parts))
	for _, part := range parts {
		if value, err := parseIntDefault(part, 0); err == nil {
			out = append(out, value)
		}
	}
	return out
}

// Factory builds a provider from its resolved settings. ok is false when the
// required settings are missing, so an operator can list a provider in
// TELESRV_PAYMENT_PROVIDERS without credentials and simply get it skipped.
type Factory func(Settings) (Provider, bool)

var providerFactories = map[string]Factory{}

func registerFactory(name string, factory Factory) {
	providerFactories[strings.ToLower(strings.TrimSpace(name))] = factory
}

// Build constructs the named provider, or reports ok=false if the name is
// unknown or its required settings are absent.
func Build(name string, settings map[string]string) (Provider, bool) {
	factory, ok := providerFactories[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return nil, false
	}
	return factory(Settings(settings))
}

// HasFactory reports whether a provider id has a registered factory.
func HasFactory(name string) bool {
	_, ok := providerFactories[strings.ToLower(strings.TrimSpace(name))]
	return ok
}

// FactoryNames returns the registered provider ids (used by tests and docs).
func FactoryNames() []string {
	names := make([]string, 0, len(providerFactories))
	for name := range providerFactories {
		names = append(names, name)
	}
	return names
}
