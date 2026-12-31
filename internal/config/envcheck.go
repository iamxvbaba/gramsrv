package config

import (
	"fmt"
	"os"
	"sort"
	"strings"
)

// envcheck.go enforces CFG-003 at runtime: a TELESRV_* key read from the
// environment but absent from the registry is a typo or a stray injection. In
// production mode that fails startup; in development it is only advisory (the
// existing drift warning in drift.go covers the file).
//
// The deployment-helper names below are TELESRV_* variables used only by the
// Docker Compose topology (healthchecks, listen hosts, published ports, build
// metadata). They are not application settings, so they are exempt; keep this
// list in sync with deploy/docker/compose*.yaml.

var deploymentHelperEnv = map[string]bool{
	"TELESRV_ADMIN_API_PORT":         true,
	"TELESRV_ADMIN_HEALTH_IP":        true,
	"TELESRV_ADMIN_LISTEN_HOST":      true,
	"TELESRV_ADMIN_PORT":             true,
	"TELESRV_BUILD_BRANCH":           true,
	"TELESRV_BUILD_COMMIT":           true,
	"TELESRV_BUILD_DATE":             true,
	"TELESRV_BUILD_TREE_STATE":       true,
	"TELESRV_IMAGE_PREFIX":           true,
	"TELESRV_IMAGE_TAG":              true,
	"TELESRV_LOCAL_LISTEN_HOST":      true,
	"TELESRV_LIVESTREAM_RTMP_PORT":   true,
	"TELESRV_POSTGRES_HOST_PORT":     true,
	"TELESRV_PUBLIC_LINK_PORT":       true,
	"TELESRV_PUBLIC_LISTEN_HOST":     true,
	"TELESRV_REDIS_HOST_PORT":        true,
	"TELESRV_RSA_IDENTITY_MODE":      true,
	"TELESRV_SERVER_BUILD_TARGET":    true,
	"TELESRV_SERVER_HEALTH_IP":       true,
	"TELESRV_SERVER_HEALTH_URL_HOST": true,
	"TELESRV_SERVER_PORT":            true,
	"TELESRV_STICKER_SEED_HOST_DIR":  true,
}

// testHelperEnv are TELESRV_* names used only by this repository's test
// infrastructure (the opt-in Postgres integration DSN and the compose-stack
// opt-in). They are never application settings, so an operator's production
// environment does not carry them; exempting them keeps `go test ./internal/config`
// hermetic even when the harness exports them.
var testHelperEnv = map[string]bool{
	"TELESRV_RUN_COMPOSE_INTEGRATION": true,
	"TELESRV_TEST_POSTGRES_DSN":       true,
}

// IsDynamicKeyFamily reports whether key names a documented dynamic family
// (per-gateway payment settings, per-provider AI settings) that is resolved at
// runtime from a provider list rather than registered individually.
func IsDynamicKeyFamily(key string) bool {
	if strings.HasPrefix(key, "TELESRV_PAYMENT_") {
		return true
	}
	if strings.HasPrefix(key, "TELESRV_AI_") {
		switch key {
		case "TELESRV_AI_ENABLED", "TELESRV_AI_PROVIDERS", "TELESRV_AI_TIMEOUT",
			"TELESRV_AI_RATE_LIMIT", "TELESRV_AI_RATE_WINDOW", "TELESRV_AI_LOG_CONTENT":
			return false
		}
		return true
	}
	return false
}

// unknownEnvKeys returns the environment's unregistered TELESRV_* keys.
func unknownEnvKeys() []string {
	registered := registeredKeys()
	var out []string
	seen := map[string]bool{}
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(key, "TELESRV_") || seen[key] {
			continue
		}
		seen[key] = true
		if key == "TELESRV_CONFIG" || deploymentHelperEnv[key] || testHelperEnv[key] || IsDynamicKeyFamily(key) {
			continue
		}
		if _, ok := registered[key]; ok {
			continue
		}
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// checkUnknownEnv implements CFG-003's runtime half: fail in production, warn in
// development. Development returns the ignored keys so the caller can log them
// through the configured structured logger after startup.
func checkUnknownEnv(mode string) ([]string, error) {
	unknown := unknownEnvKeys()
	if len(unknown) == 0 {
		return nil, nil
	}
	if mode == ConfigModeProduction {
		return nil, fmt.Errorf("unregistered TELESRV_* environment variables (use a registered key or remove them): %s", strings.Join(unknown, ", "))
	}
	return unknown, nil
}
