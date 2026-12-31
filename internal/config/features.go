package config

import (
	"context"
	"fmt"
	"sort"
)

// Feature catalog: every user-visible capability declared once. The registry
// describes values; the feature catalog describes what an operator turns on,
// what it depends on, and what disabling it means.
//
// CFG-042: every registry key belongs to exactly one feature.
// CFG-043: every package under internal/app has a FeatureSpec.
// CFG-044: every feature declares Owner, Docs, Category and i18n keys.
// CFG-045: Requires/Conflicts form an acyclic graph.

// DisableMode is what disabling a feature does to existing data.
type DisableMode int

const (
	// DisableStops stops processing and hides client-visible behavior.
	DisableStops DisableMode = iota
	// DisableReadOnly keeps existing data readable but rejects writes.
	DisableReadOnly
	// DisableHides hides the entry point only.
	DisableHides
)

func (d DisableMode) String() string {
	switch d {
	case DisableStops:
		return "stops"
	case DisableReadOnly:
		return "readonly"
	case DisableHides:
		return "hides"
	default:
		return fmt.Sprintf("DisableMode(%d)", int(d))
	}
}

// DangerLevel drives the confirmation an operator must give before enabling.
type DangerLevel int

const (
	DangerNormal DangerLevel = iota
	DangerElevated
	DangerCritical
)

func (d DangerLevel) String() string {
	switch d {
	case DangerNormal:
		return "normal"
	case DangerElevated:
		return "elevated"
	case DangerCritical:
		return "critical"
	default:
		return fmt.Sprintf("DangerLevel(%d)", int(d))
	}
}

// FeatureSpec is one entry of the feature catalog.
type FeatureSpec struct {
	ID          string // stable slug, e.g. "stars-gifts"
	Title       string // i18n key
	Description string // i18n key
	Category    string // Core, Messaging, Economy, Integrations, Media, Security, Developer
	Owner       string // Go package(s) that implement the feature
	Docs        string // docs/<name>.md, may be empty
	EnabledKey  string // optional registry key; empty means always on
	DisableMode DisableMode
	Danger      DangerLevel
	Requires    []string
	Conflicts   []string
	Keys        []string // every registry key owned by this feature (derived)
	Secrets     []string // every secret key owned by this feature (derived)
	SetupCheck  func(ctx context.Context, cfg Config) error
}

var (
	featureByID  = map[string]*FeatureSpec{}
	featureOrder []string
)

func registerFeature(f FeatureSpec) {
	if f.ID == "" {
		panic("config: FeatureSpec with empty ID")
	}
	if _, dup := featureByID[f.ID]; dup {
		panic(fmt.Sprintf("config: duplicate feature id %s", f.ID))
	}
	if f.Category == "" {
		panic(fmt.Sprintf("config: feature %s has empty Category", f.ID))
	}
	if f.Title == "" {
		f.Title = "feature." + f.ID + ".title"
	}
	if f.Description == "" {
		f.Description = "feature." + f.ID + ".description"
	}
	stored := f
	featureByID[f.ID] = &stored
	featureOrder = append(featureOrder, f.ID)
}

func init() {
	for _, f := range featureCatalog {
		registerFeature(f)
	}
}

// sealFeatures links the registry and the feature catalog together and checks
// the cross-cutting invariants. It runs after both init() blocks (registry
// specs and the catalog) because seal() is invoked from the test/all-in-one
// entry point below.
func sealFeatures() {
	seal()
	keys := keysByFeature()
	// Derive Keys/Secrets and check every registry key has a real feature.
	for _, key := range registryOrder {
		spec := registryByKey[key]
		f, ok := featureByID[spec.Feature]
		if !ok {
			panic(fmt.Sprintf("config: registry key %s names unknown feature %q", key, spec.Feature))
		}
		if spec.Secret {
			f.Secrets = append(f.Secrets, key)
		}
	}
	for id, f := range featureByID {
		f.Keys = keys[id]
		if f.Keys == nil {
			f.Keys = []string{}
		}
		if f.Secrets == nil {
			f.Secrets = []string{}
		}
		sort.Strings(f.Secrets)
	}
	// EnabledKey must be a real key owned by this feature.
	for _, id := range featureOrder {
		f := featureByID[id]
		if f.EnabledKey != "" {
			spec, ok := registryByKey[f.EnabledKey]
			if !ok {
				panic(fmt.Sprintf("config: feature %s EnabledKey %s is not registered", id, f.EnabledKey))
			}
			if spec.Feature != id {
				panic(fmt.Sprintf("config: feature %s EnabledKey %s belongs to %s", id, f.EnabledKey, spec.Feature))
			}
		}
		for _, dep := range f.Requires {
			if _, ok := featureByID[dep]; !ok {
				panic(fmt.Sprintf("config: feature %s requires unknown feature %s", id, dep))
			}
		}
		for _, c := range f.Conflicts {
			if _, ok := featureByID[c]; !ok {
				panic(fmt.Sprintf("config: feature %s conflicts with unknown feature %s", id, c))
			}
		}
	}
	checkFeatureAcyclic()
}

// checkFeatureAcyclic rejects a Requires graph with a cycle (CFG-045).
func checkFeatureAcyclic() {
	const (
		white = 0
		gray  = 1
		black = 2
	)
	state := map[string]int{}
	var visit func(id string, path []string)
	visit = func(id string, path []string) {
		switch state[id] {
		case gray:
			panic(fmt.Sprintf("config: feature dependency cycle: %v -> %s", path, id))
		case black:
			return
		}
		state[id] = gray
		for _, dep := range featureByID[id].Requires {
			visit(dep, append(path, id))
		}
		state[id] = black
	}
	for _, id := range featureOrder {
		visit(id, nil)
	}
}

// FeatureCatalog returns every FeatureSpec, in declaration order.
func FeatureCatalog() []FeatureSpec {
	ensureSealed()
	out := make([]FeatureSpec, 0, len(featureOrder))
	for _, id := range featureOrder {
		out = append(out, *featureByID[id])
	}
	return out
}

// Feature returns one FeatureSpec by id.
func Feature(id string) (FeatureSpec, bool) {
	ensureSealed()
	f, ok := featureByID[id]
	if !ok {
		return FeatureSpec{}, false
	}
	return *f, true
}

// featureCatalog is the complete set. Every package under internal/app appears
// as the Owner of at least one feature; infra features cover the rest.
var featureCatalog = []FeatureSpec{
	// ---- Core -------------------------------------------------------------
	{ID: "server-networking", Category: "Core", Owner: "cmd/telesrv, internal/mtprotoedge", Docs: "docs/configuration.en.md", Danger: DangerCritical},
	{ID: "logging", Category: "Core", Owner: "internal/observability"},
	{ID: "websocket", Category: "Core", Owner: "internal/mtprotoedge", EnabledKey: "TELESRV_WEBSOCKET_ENABLE", Docs: "docs/configuration.en.md"},
	{ID: "bot-api", Category: "Core", Owner: "internal/botapi", Docs: "docs/bot-api.md"},
	{ID: "rpc-budgets", Category: "Core", Owner: "internal/mtprotoedge", Danger: DangerElevated},
	{ID: "admin-panel", Category: "Core", Owner: "internal/adminapi, cmd/telesrv-admin", Danger: DangerCritical},
	{ID: "database-redis", Category: "Core", Owner: "internal/store/postgres, internal/store/redisstore", EnabledKey: "", Danger: DangerCritical},
	{ID: "retention", Category: "Core", Owner: "internal/app/ephemeral"},
	{ID: "read-model", Category: "Core", Owner: "internal/app/readmodel, internal/readmodelcache"},
	{ID: "updates", Category: "Core", Owner: "internal/app/updates"},
	{ID: "presence", Category: "Core", Owner: "internal/app/updates"},
	{ID: "authkey-cache", Category: "Core", Owner: "internal/mtprotoedge"},
	{ID: "login-codes", Category: "Core", Owner: "internal/app/auth"},
	{ID: "seed-data", Category: "Core", Owner: "cmd/telesrv"},
	{ID: "public-links", Category: "Core", Owner: "internal/links"},
	{ID: "system-identity", Category: "Core", Owner: "internal/app/systemidentity"},
	{ID: "account", Category: "Core", Owner: "internal/app/account"},
	{ID: "bots", Category: "Core", Owner: "internal/app/bots"},
	{ID: "help", Category: "Core", Owner: "internal/app/help"},
	{ID: "langpack", Category: "Core", Owner: "internal/app/langpack"},
	{ID: "maintenance", Category: "Core", Owner: "internal/app/maintenance"},
	{ID: "users", Category: "Core", Owner: "internal/app/users"},
	{ID: "user-projection", Category: "Core", Owner: "internal/app/userprojection"},
	{ID: "welcome-messages", Category: "Core", Owner: "internal/app/welcomemessages"},

	// ---- Messaging --------------------------------------------------------
	{ID: "messages", Category: "Messaging", Owner: "internal/app/messages"},
	{ID: "channels", Category: "Messaging", Owner: "internal/app/channels"},
	{ID: "news-feed", Category: "Messaging", Owner: "internal/rpc, internal/app/help", Docs: "docs/layer-237.md"},
	{ID: "dialogs", Category: "Messaging", Owner: "internal/app/dialogs"},
	{ID: "chatlists", Category: "Messaging", Owner: "internal/app/chatlists"},
	{ID: "communities", Category: "Messaging", Owner: "internal/app/communities"},
	{ID: "contacts", Category: "Messaging", Owner: "internal/app/contacts"},
	{ID: "peerview", Category: "Messaging", Owner: "internal/app/peerview"},
	{ID: "stories", Category: "Messaging", Owner: "internal/app/stories"},
	{ID: "polls", Category: "Messaging", Owner: "internal/app/polls"},
	{ID: "broadcast", Category: "Messaging", Owner: "internal/app/broadcast"},
	{ID: "calls", Category: "Messaging", Owner: "internal/app/phone", Danger: DangerElevated},
	{ID: "group-calls", Category: "Messaging", Owner: "internal/app/groupcalls", Danger: DangerElevated},

	// ---- Economy ----------------------------------------------------------
	{ID: "stars-gifts", Category: "Economy", Owner: "internal/app/stargifts"},
	{ID: "premium", Category: "Economy", Owner: "internal/app/premium", EnabledKey: "TELESRV_PREMIUM_GRANT_MONTHS"},
	{ID: "stars", Category: "Economy", Owner: "internal/app/stars"},
	{ID: "ton-wallet", Category: "Economy", Owner: "internal/app/wallet", Danger: DangerCritical},
	{ID: "ton-network", Category: "Economy", Owner: "internal/app/wallet", EnabledKey: "TELESRV_TON_ENABLE", Danger: DangerCritical},
	{ID: "donations", Category: "Economy", Owner: "internal/app/donations", EnabledKey: "TELESRV_DONATIONS_ENABLED", Danger: DangerCritical},
	{ID: "payment-providers", Category: "Economy", Owner: "internal/app/paymentproviders", Danger: DangerElevated},
	{ID: "dev-checkout", Category: "Economy", Owner: "internal/app/paymentproviders", EnabledKey: "TELESRV_ALLOW_DEV_PAYMENTS", Danger: DangerCritical},
	{ID: "account-rating", Category: "Economy", Owner: "internal/app/rating", EnabledKey: "TELESRV_RATING_ENABLED"},
	{ID: "collectible-usernames", Category: "Economy", Owner: "internal/app/usernames"},
	{ID: "name-auction", Category: "Economy", Owner: "internal/app/nameauction", Danger: DangerElevated},
	{ID: "onramp", Category: "Economy", Owner: "internal/app/onramp", Danger: DangerElevated},
	{ID: "giftpack", Category: "Economy", Owner: "internal/app/giftpack"},
	{ID: "ton-connect", Category: "Economy", Owner: "internal/app/tonconnect", Danger: DangerElevated},

	// ---- Integrations -----------------------------------------------------
	{ID: "otp-delivery", Category: "Integrations", Owner: "internal/otpdelivery"},
	{ID: "smtp", Category: "Integrations", Owner: "internal/otpdelivery/smtp"},
	{ID: "email-login", Category: "Integrations", Owner: "internal/app/auth", EnabledKey: "TELESRV_LOGIN_EMAIL_ENABLE", Requires: []string{"smtp"}},
	{ID: "telegram-login", Category: "Integrations", Owner: "internal/app/telegramlogin", EnabledKey: "TELESRV_TELEGRAM_LOGIN_ENABLE", Requires: []string{"public-web"}, Danger: DangerElevated},
	{ID: "serverless", Category: "Integrations", Owner: "internal/serverless", EnabledKey: "TELESRV_SERVERLESS_ENABLE", Docs: "docs/serverless.md", Danger: DangerElevated},
	{ID: "push", Category: "Integrations", Owner: "internal/push", EnabledKey: "TELESRV_PUSH_ENABLED"},
	{ID: "maps", Category: "Integrations", Owner: "internal/app/files"},
	{ID: "geoip", Category: "Integrations", Owner: "internal/geoip"},
	{ID: "ai-translation", Category: "Integrations", Owner: "internal/app/ai", EnabledKey: "TELESRV_AI_ENABLED"},
	{ID: "agent", Category: "Integrations", Owner: "internal/app/agent", Docs: "docs/layer-238-239.md"},
	{ID: "translation", Category: "Integrations", Owner: "internal/app/translation", EnabledKey: "TELESRV_TRANSLATION_ENABLED"},
	{ID: "transcription", Category: "Integrations", Owner: "internal/app/transcription"},
	{ID: "verification", Category: "Integrations", Owner: "internal/app/verification", EnabledKey: "TELESRV_VERIFICATION_ENABLED"},
	{ID: "bot-verification", Category: "Integrations", Owner: "internal/app/botverification", EnabledKey: "TELESRV_BOT_VERIFICATION_ENABLED"},
	{ID: "custom-fragment", Category: "Integrations", Owner: "internal/app/stargifts", EnabledKey: "TELESRV_CUSTOM_FRAGMENT_ENABLE", Danger: DangerCritical},

	// ---- Media ------------------------------------------------------------
	{ID: "storage-media", Category: "Media", Owner: "internal/app/files", Danger: DangerCritical},
	{ID: "files", Category: "Media", Owner: "internal/app/files"},
	{ID: "media-seed", Category: "Media", Owner: "cmd/telesrv"},
	{ID: "livestream", Category: "Media", Owner: "internal/app/livestream", EnabledKey: "TELESRV_LIVESTREAM_ENABLE", Danger: DangerElevated},
	{ID: "sfu", Category: "Media", Owner: "internal/sfu", EnabledKey: "TELESRV_SFU_ENABLE"},
	{ID: "turn", Category: "Media", Owner: "internal/turnsrv", EnabledKey: "TELESRV_TURN_ENABLE"},
	{ID: "themes", Category: "Media", Owner: "internal/app/themes"},

	// ---- Security ---------------------------------------------------------
	{ID: "abuse-hardening", Category: "Security", Owner: "internal/app/moderation", Docs: "docs/abuse-hardening.md"},
	{ID: "moderation", Category: "Security", Owner: "internal/app/moderation"},
	{ID: "passkey", Category: "Security", Owner: "internal/app/passkey"},
	{ID: "privacy", Category: "Security", Owner: "internal/app/privacy"},
	{ID: "secret-chat", Category: "Security", Owner: "internal/app/secretchat"},
	{ID: "simbind", Category: "Security", Owner: "internal/app/simbind", EnabledKey: "TELESRV_SIM_BIND_ENABLE", Docs: "docs/layer-237.md"},
	{ID: "authdiagnostics", Category: "Security", Owner: "internal/app/authdiagnostics"},

	// ---- Developer --------------------------------------------------------
	{ID: "client-updates", Category: "Developer", Owner: "cmd/telesrv-update"},
	{ID: "public-web", Category: "Developer", Owner: "internal/web"},
	{ID: "app-links", Category: "Developer", Owner: "internal/links"},
	{ID: "branding", Category: "Developer", Owner: "internal/branding"},
	{ID: "rate-limits", Category: "Developer", Owner: "internal/app/messages"},
	{ID: "clienttelemetry", Category: "Developer", Owner: "internal/app/clienttelemetry"},
}
