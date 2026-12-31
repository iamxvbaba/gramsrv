package config

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Manually registered specs: settings that are not read through the legacy
// envOr helpers in config.go. They are part of the registry just the same.
//
//   - TELESRV_LOG_LEVEL is read by the process logger (internal/observability),
//     not by internal/config, but it is a .env.example key and so must be
//     registered (CFG-052).
//   - The bootstrap keys (TELESRV_CONFIG_MODE and TELESRV_VAULT_*) select the
//     configuration mode and the Vault connection. CFG section 4.1/7.1: they
//     come from the deployment environment only and MUST NOT be editable in the
//     UI (Spec.Bootstrap).
func init() {
	register(Spec{
		Key: "TELESRV_LOG_LEVEL", Group: "Logging", Feature: "logging",
		Label:       "log level",
		Description: "zap level for the server logger: debug | info | warn | error. info is the production default; debug logs one line per frame on some hot paths.",
		Type:        TypeEnum, Enum: []string{"debug", "info", "warn", "error"}, Default: "info",
		Reload: ReloadHot, EnabledByDefault: true,
	})
	register(Spec{
		Key: "TELESRV_LOG_FORMAT", Group: "Logging", Feature: "logging",
		Label:       "log format",
		Description: "output format of the server logger: console (default development text), json (one JSON object per line for log shippers), or journald (text without the process timestamp, for systemd-journald). Commented out in .env.example so the systemd unit's journald default applies unless explicitly set.",
		Type:        TypeEnum, Enum: []string{"console", "json", "journald"}, Default: "console",
		Reload: ReloadRestart, EnabledByDefault: false,
	})
	// Statistics zoom/async graph tokens and contact export tokens are signed
	// by the rpc layer from loaded configuration. Multi-instance deployments
	// must share these secrets so a token issued by one node validates on
	// another; empty generates an in-process random key (single-instance use).
	register(Spec{
		Key: "TELESRV_STATS_TOKEN_SECRET", Group: "Advanced: Connection & RPC Budgets", Feature: "server-networking",
		Label:       "stats token secret",
		Description: "HMAC secret for signed statistics zoom/async graph tokens. Set the same value on every instance so tokens issued by one node validate on another; empty uses a per-process random key.",
		Type:        TypeString, Default: "", Secret: true, Reload: ReloadRestart, EnabledByDefault: false,
	})
	register(Spec{
		Key: "TELESRV_CONTACT_TOKEN_SECRET", Group: "Public Links", Feature: "public-links",
		Label:       "contact token secret",
		Description: "HMAC secret for signed contacts.exportContactToken URLs. Set the same value on every instance so contact links issued by one node validate on another; empty uses a per-process random key.",
		Type:        TypeString, Default: "", Secret: true, Reload: ReloadRestart, EnabledByDefault: false,
	})

	// ---- Configuration mode and Vault bootstrap (L0) ----------------------
	register(Spec{
		Key: "TELESRV_CONFIG_MODE", Group: "Configuration Center", Feature: "admin-panel",
		Label:       "config mode",
		Description: "development (default when unset) keeps the legacy .env loader; production ignores .env, requires Vault for secrets and hides the .env editor. Any other value fails startup.",
		Type:        TypeEnum, Enum: []string{"development", "production"}, Default: "development",
		Reload: ReloadRestart, Bootstrap: true, EnabledByDefault: true,
	})
	register(Spec{
		Key: "TELESRV_VAULT_ADDR", Group: "Configuration Center", Feature: "admin-panel",
		Label:       "vault address",
		Description: "Vault base URL. Required in production mode.",
		Type:        TypeString, Default: "", Reload: ReloadRestart, Bootstrap: true, EnabledByDefault: false, Required: true,
	})
	register(Spec{
		Key: "TELESRV_VAULT_ROLE", Group: "Configuration Center", Feature: "admin-panel",
		Label:       "vault auth role",
		Description: "Kubernetes or AppRole role name. Required in production mode.",
		Type:        TypeString, Default: "", Reload: ReloadRestart, Bootstrap: true, EnabledByDefault: false, Required: true,
	})
	register(Spec{
		Key: "TELESRV_VAULT_NAMESPACE", Group: "Configuration Center", Feature: "admin-panel",
		Label:       "vault namespace",
		Description: "Vault Enterprise namespace. Optional.",
		Type:        TypeString, Default: "", Reload: ReloadRestart, Bootstrap: true, EnabledByDefault: false,
	})
	register(Spec{
		Key: "TELESRV_VAULT_CACERT", Group: "Configuration Center", Feature: "admin-panel",
		Label:       "vault CA bundle",
		Description: "CA bundle path used to verify the Vault TLS certificate. Optional.",
		Type:        TypeString, Default: "", Reload: ReloadRestart, Bootstrap: true, EnabledByDefault: false,
	})
	register(Spec{
		Key: "TELESRV_VAULT_AUTH_MOUNT", Group: "Configuration Center", Feature: "admin-panel",
		Label:       "vault auth mount",
		Description: "Vault auth method mount path. Defaults to kubernetes.",
		Type:        TypeString, Default: "kubernetes", Reload: ReloadRestart, Bootstrap: true, EnabledByDefault: false,
	})
	register(Spec{
		Key: "TELESRV_VAULT_TOKEN", Group: "Configuration Center", Feature: "admin-panel",
		Label:       "vault token",
		Description: "A narrowly scoped Vault token for write-only secret operations. Preferred alternative is Kubernetes auth via TELESRV_VAULT_ROLE.",
		Type:        TypeString, Default: "", Secret: true, Reload: ReloadRestart, Bootstrap: true, EnabledByDefault: false,
	})
	register(Spec{
		Key: "TELESRV_VAULT_TOKEN_FILE", Group: "Configuration Center", Feature: "admin-panel",
		Label:       "vault token file",
		Description: "Path to a file containing the Vault token, for token-delivery via Vault Agent or a mounted secret.",
		Type:        TypeString, Default: "", Reload: ReloadRestart, Bootstrap: true, EnabledByDefault: false,
	})
	register(Spec{
		Key: "TELESRV_VAULT_SECRET_PATH", Group: "Configuration Center", Feature: "admin-panel",
		Label:       "vault secret path",
		Description: "KV v2 path (inside the mount) that holds the secret key/value map. Defaults to telesrv/config.",
		Type:        TypeString, Default: "telesrv/config", Reload: ReloadRestart, Bootstrap: true, EnabledByDefault: false,
	})

	// Standalone update CDN settings (cmd/telesrv-update). They are read by that
	// binary directly rather than by internal/config, but they are .env.example
	// keys and must be registered so CFG-003 does not reject a deployment that
	// sets them.
	register(Spec{
		Key: "TELESRV_UPDATE_LISTEN", Group: "Client Updates", Feature: "client-updates",
		Label:       "update service listen",
		Description: "Listen address of the standalone update CDN (cmd/telesrv-update). Consumed by that separate process, so a change here takes effect when it is restarted, not when telesrv restarts.",
		Type:        TypeString, Default: "127.0.0.1:2402", Reload: ReloadRestart, EnabledByDefault: true,
	})
	register(Spec{
		Key: "TELESRV_UPDATE_MANIFEST", Group: "Client Updates", Feature: "client-updates",
		Label:       "update manifest path",
		Description: "Path to the update manifest JSON served by cmd/telesrv-update. Consumed by that separate process, not by telesrv.",
		Type:        TypeString, Default: "data/updates/manifest.json", Reload: ReloadRestart, EnabledByDefault: true,
	})
	register(Spec{
		Key: "TELESRV_UPDATE_FILES_DIR", Group: "Client Updates", Feature: "client-updates",
		Label:       "update files directory",
		Description: "Directory of update artifacts served by cmd/telesrv-update. Consumed by that separate process, not by telesrv.",
		Type:        TypeString, Default: "data/updates/files", Reload: ReloadRestart, EnabledByDefault: true,
	})
}

// ParseValue converts a raw string (as stored in Postgres or Vault) into the
// typed value for a Spec. It is the single parse point shared by the future
// snapshot manager and tests.
func ParseValue(s Spec, raw string) (any, error) {
	raw = strings.TrimSpace(raw)
	switch s.Type {
	case TypeBool:
		switch strings.ToLower(raw) {
		case "true", "1", "yes", "on":
			return true, nil
		case "false", "0", "no", "off":
			return false, nil
		default:
			return nil, fmt.Errorf("%s: %q is not a boolean", s.Key, raw)
		}
	case TypeInt:
		n, err := strconv.Atoi(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.Key, err)
		}
		return n, nil
	case TypeInt64:
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.Key, err)
		}
		return n, nil
	case TypeDuration:
		d, err := time.ParseDuration(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.Key, err)
		}
		return d, nil
	case TypeList:
		if raw == "" {
			return []string(nil), nil
		}
		parts := strings.Split(raw, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		return out, nil
	default:
		return raw, nil
	}
}

// ValueToString renders a typed value back to its canonical string form.
func ValueToString(s Spec, v any) string {
	if s.Secret {
		return "[REDACTED]"
	}
	switch s.Type {
	case TypeBool:
		if b, _ := v.(bool); b {
			return "true"
		}
		return "false"
	case TypeDuration:
		if d, ok := v.(time.Duration); ok {
			return d.String()
		}
	case TypeList:
		if list, ok := v.([]string); ok {
			return strings.Join(list, ",")
		}
	}
	return fmt.Sprint(v)
}

// Redact returns the value for output paths: a secret is always redacted
// (CFG-033/CFG-034).
func (s Spec) Redact(v any) string {
	if s.Secret {
		return "[REDACTED]"
	}
	return ValueToString(s, v)
}
