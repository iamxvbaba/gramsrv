package config

import (
	"fmt"
	"strings"
	"time"
)

// snapshot.go builds a validated Snapshot from a base Config and the Postgres
// override rows. Overrides are validated against their registry Spec; the
// resolved Config overlays the hot subset of settings so a subscriber can read
// them from Config directly (docs/configuration-center.md section 4.2/4.3).

// BuildOptions carries the provenance recorded on the snapshot.
type BuildOptions struct {
	Mode   string
	Origin string
}

// BuildSnapshot validates each override and returns the snapshot. base is the
// legacy loader's result (its defaults and env values); overrides are the live
// Postgres overrides layered on top for the hot subset.
//
// A key that is not registered, is bootstrap-only, or is a secret is refused:
// those never travel through the non-secret override path.
func BuildSnapshot(base Config, overrides map[string]string, version uint64, opts BuildOptions) (Snapshot, error) {
	values := make(map[string]any, len(overrides))
	for key, raw := range overrides {
		spec, ok := Lookup(key)
		if !ok {
			return Snapshot{}, fmt.Errorf("unknown configuration key %s", key)
		}
		if spec.Bootstrap {
			return Snapshot{}, fmt.Errorf("%s is bootstrap-only and cannot be overridden", key)
		}
		if spec.Secret {
			return Snapshot{}, fmt.Errorf("%s is a secret and must go through the secrets surface", key)
		}
		parsed, err := ParseValue(spec, raw)
		if err != nil {
			return Snapshot{}, err
		}
		if spec.Type == TypeEnum && len(spec.Enum) > 0 {
			allowed := false
			for _, candidate := range spec.Enum {
				if strings.EqualFold(strings.TrimSpace(raw), candidate) {
					allowed = true
					break
				}
			}
			if !allowed {
				return Snapshot{}, fmt.Errorf("%s must be one of %s", key, strings.Join(spec.Enum, ", "))
			}
		}
		if spec.Required && strings.TrimSpace(raw) == "" {
			return Snapshot{}, fmt.Errorf("%s is required", key)
		}
		if spec.Validate != nil {
			if err := spec.Validate(parsed); err != nil {
				return Snapshot{}, fmt.Errorf("%s: %w", key, err)
			}
		}
		values[key] = parsed
	}

	cfg := base
	applyHotValues(&cfg, values)
	snap := Snapshot{
		Version: version,
		Source:  Source{Mode: opts.Mode, Origin: opts.Origin},
		Values:  values,
		Config:  cfg,
	}
	if err := snap.validate(); err != nil {
		return Snapshot{}, err
	}
	return snap, nil
}

// applyHotValues overlays the hot subset of settings onto a Config copy. Keys
// it does not know stay available in Snapshot.Values for a consumer that reads
// them directly; this switch only covers fields a subscriber needs through
// Config.
func applyHotValues(cfg *Config, values map[string]any) {
	for key, value := range values {
		switch key {
		case "TELESRV_LOG_LEVEL":
			cfg.LogLevel = asString(value)
		case "TELESRV_STRICT_DC_CHECK":
			cfg.StrictDCCheck = asBool(value)
		case "TELESRV_CHECK_NUMBER_FORMAT":
			cfg.CheckNumberFormat = asBool(value)
		case "TELESRV_WEBSOCKET_ENABLE":
			cfg.WebSocketEnable = asBool(value)
		case "TELESRV_ALLOW_DEV_PAYMENTS":
			cfg.AllowDevPayments = asBool(value)
		case "TELESRV_PUSH_ENABLED":
			cfg.PushEnabled = asBool(value)
		case "TELESRV_VERIFICATION_ENABLED":
			cfg.VerificationEnabled = asBool(value)
		case "TELESRV_BOT_VERIFICATION_ENABLED":
			cfg.BotVerificationEnabled = asBool(value)
		case "TELESRV_RATING_ENABLED":
			cfg.RatingEnabled = asBool(value)
		case "TELESRV_AI_ENABLED":
			cfg.AIEnabled = asBool(value)
		case "TELESRV_TRANSLATION_ENABLED":
			cfg.TranslationEnabled = asBool(value)
		case "TELESRV_PUBLIC_WEB_LANGUAGE":
			cfg.PublicWebLanguage = asString(value)
		case "TELESRV_SEND_RATE_LIMIT":
			cfg.SendRateLimit = asInt(value)
		case "TELESRV_SEND_RATE_WINDOW":
			cfg.SendRateWindow = asDuration(value)
		case "TELESRV_CATCHUP_RATE_LIMIT":
			cfg.CatchupRateLimit = asInt(value)
		case "TELESRV_CATCHUP_RATE_WINDOW":
			cfg.CatchupRateWindow = asDuration(value)
		}
	}
}

func asString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func asBool(v any) bool {
	b, _ := v.(bool)
	return b
}

func asInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	}
	return 0
}

func asDuration(v any) time.Duration {
	if d, ok := v.(time.Duration); ok {
		return d
	}
	return 0
}
