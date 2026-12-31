// Package config loads and validates telesrv's runtime configuration.
package config

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/language"

	"telesrv/internal/branding"
	"telesrv/internal/domain"
	"telesrv/internal/links"
	"telesrv/internal/ton"
)

const (
	defaultConfigFile  = ".env"
	defaultCountryCode = "CN"
)

// Configuration modes selected by TELESRV_CONFIG_MODE (docs/configuration-center.md §4.1).
const (
	// ConfigModeDevelopment keeps the legacy behaviour: `.env` is read and the
	// .env editor is available.
	ConfigModeDevelopment = "development"
	// ConfigModeProduction ignores `.env`, requires secrets to be delivered by
	// the platform (Vault Agent/VSO), and hides the .env editor.
	ConfigModeProduction = "production"
)

// configModeFromEnv validates TELESRV_CONFIG_MODE. An unset value defaults to
// development; any value outside the two modes fails startup.
func configModeFromEnv() (string, error) {
	raw := strings.TrimSpace(os.Getenv("TELESRV_CONFIG_MODE"))
	switch raw {
	case "":
		return ConfigModeDevelopment, nil
	case ConfigModeDevelopment, ConfigModeProduction:
		return raw, nil
	default:
		return "", fmt.Errorf("TELESRV_CONFIG_MODE must be %q or %q, got %q", ConfigModeDevelopment, ConfigModeProduction, raw)
	}
}

// OnrampProviderConfig declares one wallet on-ramp gateway. It is parsed from
// the TELESRV_ONRAMP_PROVIDERS JSON array. It carries only gateway metadata plus
// the server-side TON price; createOnrampSession opens a wallet_topup payment
// intent through the paymentproviders stack, so no invoice gateway is attached
// here.
type OnrampProviderConfig struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Currency  string   `json:"currency"`
	Crypto    []string `json:"crypto"`
	Base      []string `json:"base"`
	MinAmount string   `json:"min_amount"`
	MaxAmount string   `json:"max_amount"`
	Methods   []string `json:"methods"`
	// NanotonPerUnit is the nanoton credited per whole base-currency unit for a
	// wallet top-up. It is the server-side price that sizes the credit; zero
	// leaves wallet top-ups failing closed.
	NanotonPerUnit int64 `json:"nanoton_per_unit"`
}

// Config is telesrv's runtime configuration.
type Config struct {
	// ListenAddr is the MTProto TCP listen address.
	// It must match the self-hosted DC address/port the TDesktop patch points at (recorded in docs/tdesktop-patch-notes.md).
	ListenAddr string
	// WebSocketEnable enables MTProto-over-WebSocket multiplexing on the same port (WebA/telegram-tt).
	WebSocketEnable bool
	// WebSocketAllowedOrigins lists page origins allowed to initiate a browser WS upgrade; "*" is only for temporary debugging.
	WebSocketAllowedOrigins []string
	// AdvertiseIP is the externally reachable IP written into help.getConfig DCOptions (clients use it to connect to this DC).
	AdvertiseIP string
	// RSAKeyPath is the PEM path of the server RSA private key; generated automatically when missing.
	RSAKeyPath string
	// DC is this server's DC ID.
	DC int
	// DefaultCountryCode is the ISO 3166-1 alpha-2 country code returned by help.getNearestDc.
	// The client login page preselects the country and international dialing code from it; e.g. CN maps to +86.
	DefaultCountryCode string
	// StrictDCCheck enables the default-off key-exchange DC-label diagnostic.
	// The normal single-backend mode accepts every wire int32 label without
	// partitioning auth keys, sessions, or business state. See
	// mtprotoedge.Options.StrictDC for the optional strict behavior.
	StrictDCCheck bool
	// LogLevel is the zap level of the process logger (debug|info|warn|error).
	// It is a Hot setting: a change is applied to the live logger without a
	// restart (see cmd/telesrv's config reloader).
	LogLevel string
	// LogFormat is the process logger output format (console|json|journald).
	LogFormat string
	// UnknownEnvKeys lists unregistered TELESRV_* environment variables ignored
	// in development mode (empty in production, where they fail startup). The
	// caller logs them through its structured logger after it is configured.
	UnknownEnvKeys []string
	// ConfigMode is TELESRV_CONFIG_MODE: development (default) keeps the .env
	// loader; production ignores .env and expects platform-delivered secrets.
	ConfigMode string
	// Vault bootstrap (L0) for the Configuration Center's secret store. These
	// are read the same way as every other setting (process env, then .env in
	// development) so a deployment can inject them either way.
	VaultAddr       string
	VaultRole       string
	VaultNamespace  string
	VaultCACert     string
	VaultAuthMount  string
	VaultToken      string
	VaultTokenFile  string
	VaultSecretPath string
	// CheckNumberFormat requires ordinary phone numbers to pass assigned-range validation. Off by default,
	// so a 4-32 digit, non-zero-leading number a national numbering plan cannot describe may still be used as
	// a login identity. +888 virtual numbers and reserved system numbers keep their own separate rules.
	CheckNumberFormat bool
	// MTProtoMaxConnections / PerIP cover the full physical connection lifecycle from raw Accept, codec sniff
	// and handshake to authenticated session; a negative value disables the corresponding admission limit.
	MTProtoMaxConnections      int
	MTProtoMaxConnectionsPerIP int
	// MTProtoMaxConcurrentHandshakes limits concurrency of the expensive RSA/DH exchange; a negative value disables it.
	MTProtoMaxConcurrentHandshakes int
	// MTProto RPC uses the Server's shared fair scheduler; the per-connection and global budgets together limit
	// goroutines, queued tasks and request memory charge. legacy charge equals the copied body, while
	// exact charge is a conservative materialization upper bound before typed decode and is not equal to wire bytes.
	MTProtoRPCMaxInflight    int
	MTProtoRPCQueueSize      int
	MTProtoRPCTimeout        time.Duration
	MTProtoRPCGlobalWorkers  int
	MTProtoRPCGlobalMaxTasks int
	MTProtoRPCGlobalMaxBytes int64
	// Delivery-hook workers execute post-response correctness transitions. The
	// separate pending budget covers reserved + queued + running hooks.
	MTProtoRPCDeliveryHookWorkers    int
	MTProtoRPCDeliveryHookMaxPending int
	// Pending ownership and compact completed receipts share three-level
	// global/raw-auth/session entry accounting. Result bodies are never cached
	// here; the logical-session outbox owns unacknowledged wire bytes.
	MTProtoRPCExecutionMaxEntries        int
	MTProtoRPCExecutionAuthMaxEntries    int
	MTProtoRPCExecutionSessionMaxEntries int
	MTProtoRPCExecutionPendingPerAuth    int
	// MTProtoInboundFrameGlobalMaxBytes is the process-wide in-flight budget for transport wire + maximum
	// decrypted plaintext; it is reserved after the frame length is read and before the payload is allocated.
	MTProtoInboundFrameGlobalMaxBytes int64
	// The MTProto outbound mailbox is bounded per connection; the resend pending body is separately constrained by the Server's global budget.
	MTProtoOutboundQueueSize              int
	MTProtoOutboundControlQueueSize       int
	MTProtoOutboundTrackedGlobalMaxBytes  int64
	MTProtoOutboundCriticalGlobalMaxBytes int64
	MTProtoOutboundWriteGlobalMaxBytes    int64

	// DebugAddr is the listen address of the net/http/pprof debug endpoint (CPU/heap/goroutine/mutex/block profiling).
	// telesrv is a host process, not inside docker, so docker stats cannot see it and performance analysis relies
	// mainly on this endpoint. It binds only 127.0.0.1 by default to avoid exposing profile data; empty disables it.
	// For remote captures in production use an SSH tunnel; do not change it to 0.0.0.0.
	DebugAddr string
	// BotAPIAddr is the listen address of the minimal HTTP Bot API gateway; empty disables it. The gateway reuses
	// the MTProto app/store source of truth and keeps no separate bot state.
	BotAPIAddr string
	// BotAPIWebhookAllowPrivateNetworks permits webhooks to access internal services.
	// Enable only when all bots are trusted. Proxies remain disabled.
	BotAPIWebhookAllowPrivateNetworks bool
	// BotAPIPublicURL is the client-reachable Bot API base URL that BotFather
	// shows next to a token; empty shows none.
	BotAPIPublicURL string
	// ServerlessEnabled mounts the optional Telegram Serverless (tgcloud)
	// management API on the public-link listener so the official @tgcloud/cli
	// can deploy bot projects to this server. Disabled by default; nothing is
	// mounted and no state is allocated while it is false.
	ServerlessEnabled bool
	// ServerlessBasePath is the URL path prefix the management API is served
	// under. The CLI's TG_CLOUD_API_URL must include it, e.g.
	// https://example.net/serverless.
	ServerlessBasePath string
	// ServerlessPublicBaseURL is advertised to the CLI as the origin of hosted
	// Mini App static sites (e.g. https://example.net). Empty disables site URLs.
	ServerlessPublicBaseURL string
	// ServerlessToken is an optional bootstrap CLI access token of the form
	// app<id>:<secret>. It pre-registers one serverless app at startup so the
	// feature can be evaluated before BotFather token provisioning exists.
	ServerlessToken string
	// ServerlessBotID is the numeric bot user id bound to ServerlessToken. It is
	// carried to the runtime and unused by the stub engine.
	ServerlessBotID int64
	// ServerlessEngine selects the module runtime: "stub" (no JavaScript, the
	// default) or "node" (isolated V8 via the embedded Node worker).
	ServerlessEngine string
	// ServerlessNodePath is the Node.js executable for the "node" engine; empty
	// means "node" on PATH.
	ServerlessNodePath string
	// ServerlessRuntimeRoot is a directory whose node_modules contains
	// isolated-vm, resolved by the "node" engine's worker.
	ServerlessRuntimeRoot string
	// ServerlessDataDir holds one SQLite database file per serverless app.
	ServerlessDataDir string
	// ServerlessSiteBasePath is the URL path prefix hosted Mini App sites are
	// served under, e.g. /app.
	ServerlessSiteBasePath string
	// ServerlessStore selects the project store: "memory" (default, resets on
	// restart) or "postgres".
	ServerlessStore string
	// GramsrvBotChatIDs is the exact private-chat allowlist for the built-in
	// @gramsrv operator bot. Values are numeric user/chat IDs, never usernames.
	GramsrvBotChatIDs         []int64
	StarGiftCrossCraftUserIDs []int64
	// AdminAPIAddr is the listen address of the in-process telesrv admin write API; empty disables it.
	AdminAPIAddr string
	// AdminAPIToken is the Admin API bearer token; it must be configured explicitly when AdminAPIAddr is enabled.
	AdminAPIToken string
	// PublicBaseURL is the public root URL of every client-visible telesrv link.
	// Production defaults to https://telesrv.net; locally it can be http://127.0.0.1:2401.
	PublicBaseURL string
	// StatsTokenSecret signs statistics zoom/async graph tokens. Multi-instance
	// deployments must configure the same value on every node; empty uses a
	// per-process random key (single-instance use only).
	StatsTokenSecret string
	// ContactTokenSecret signs contacts.exportContactToken URLs. Multi-instance
	// deployments must configure the same value on every node; empty uses a
	// per-process random key (single-instance use only).
	ContactTokenSecret string
	// Branding is the process-level read-only snapshot of every client-visible product name; protocol
	// identifiers, client-detection tokens and compatibility headers are not part of the branding config.
	Branding branding.Config
	// UpdatePublicURL is advertised to native clients through
	// help.getConfig.autoupdate_url_prefix. Empty disables desktop updates.
	UpdatePublicURL string
	// UpdateServiceURL is the internal HTTP endpoint used to resolve
	// help.getAppUpdate responses. It defaults to UpdatePublicURL when enabled.
	UpdateServiceURL     string
	UpdateRequestTimeout time.Duration
	// PublicAppScheme is the URL scheme used by the public landing page to auto-launch the self-hosted client.
	// It must match the scheme registered when the TDesktop/Android client was built, and must not occupy tg/http/https.
	PublicAppScheme string
	// PublicAppLinkBase is the optional host-based self-hosted-client link root, e.g.
	// owpg://example.com. When empty it keeps generating PublicAppScheme://<route>; when non-empty it
	// generates <base>/<route> while retaining the old scheme for server-side input compatibility.
	PublicAppLinkBase string
	// PublicWebBaseURL is the Web client root URL the "Open in Web" button on the public username page points to.
	PublicWebBaseURL string
	// PublicAppName is the product name shown on the public landing page; it does not participate in protocol routing.
	PublicAppName string
	// PublicWebLanguage is the fallback language for the public pages when the
	// visitor's Accept-Language names no supported language. Supported: en, ru,
	// zh. Empty means "en".
	PublicWebLanguage string
	// PublicLinkWebAddr is the listen address of the public-link landing page; empty disables it.
	// Production should listen only on loopback, with nginx reverse-proxying /<username>, /addstickers/, /addemoji/,
	// /addlist/ and the hash-only /appeal/ route to this address.
	PublicLinkWebAddr string
	// CustomDir points at an operator-managed directory whose templates/
	// subdirectory overrides the embedded public web pages file-by-file. Loaded
	// from TELESRV_CUSTOM; the --custom-path server flag overrides it.
	CustomDir string
	// CustomFragment enables mainnet withdrawal of unique Gramsrv gifts. The
	// mint authority key is file-backed; the server never exposes it to the Web
	// App. Username minting is intentionally out of scope.
	CustomFragmentEnabled bool
	// CustomFragmentPublicBaseURL may use a host distinct from PublicBaseURL so
	// native clients open withdrawal capabilities in a browser instead of
	// interpreting their path as an internal username link.
	CustomFragmentPublicBaseURL       string
	CustomFragmentSigningKeyFile      string
	CustomFragmentGiftCollection      string
	CustomFragmentCollectionName      string
	CustomFragmentMintAmountNanoton   int64
	CustomFragmentSubwalletID         int
	CustomFragmentAuthorizationTTL    time.Duration
	CustomFragmentLiteserverConfigURL string
	// CustomFragmentABI is the mint message set the configured collection
	// speaks. The zero value (unset) is v1.
	CustomFragmentABI ton.ABIVersion
	// StarGiftClaim exposes the @claim Mini App. Telegram init data binds the
	// Gramsrv profile; TON Proof plus a lite-server read binds the current wallet
	// and NFT owner before host_id is updated.
	StarGiftClaimEnabled           bool
	StarGiftClaimPublicBaseURL     string
	StarGiftClaimBotToken          string
	StarGiftClaimTestEnabled       bool
	StarGiftClaimTestPublicBaseURL string
	StarGiftClaimTestBotToken      string
	StarGiftClaimChallengeTTL      time.Duration
	StarGiftClaimProofTTL          time.Duration
	StarGiftClaimInitDataTTL       time.Duration
	// AllowDevPayments enables the local dev/fiat Stars/Premium checkout
	// (/payments/dev-stars). Denied by default; enable only in dev/test
	// environments so production never mints Stars or Premium without a real
	// XTR payment.
	AllowDevPayments bool
	// External payment providers for Stars/Premium fiat checkouts. Each is
	// enabled by its own credentials; PaymentProviderOrder selects which
	// configured provider serves the displayed Stars catalog first.
	PaymentProviderOrder     []string
	PaymentUSDToRUB          float64
	PaymentUSDToEUR          float64
	PaymentUSDToCNY          float64
	StarsTopupTiers          []domain.StarsTopupTier
	PaymentIntentTTL         time.Duration
	PaymentReconcileInterval time.Duration
	PaymentReconcileAttempts int
	PaymentIntentRetention   time.Duration
	// PaymentProviderConfigs are the external gateways enabled through
	// TELESRV_PAYMENT_PROVIDERS, each carrying its TELESRV_PAYMENT_<NAME>_*
	// settings. Using one shape for every gateway keeps the config in step with
	// the provider registry instead of growing a field per gateway.
	PaymentProviderConfigs []PaymentProviderConfig
	// TelegramLoginEnabled mounts the self-hosted Telegram Login/OIDC provider
	// on PublicLinkWebAddr. Secrets are file-backed so they are not exposed in
	// process listings or accidentally copied into tracked .env templates.
	TelegramLoginEnabled bool
	TelegramLoginIssuer  string
	// TelegramLoginAllowHTTP permits HTTP issuers and registered Login URLs on
	// any valid host/IP and port. HTTPS remains mandatory when false.
	TelegramLoginAllowHTTP         bool
	TelegramLoginSigningKeysFile   string
	TelegramLoginCodeKeysFile      string
	TelegramLoginSecretPepperFile  string
	TelegramLoginRequestTTL        time.Duration
	TelegramLoginCodeTTL           time.Duration
	TelegramLoginIDTokenTTL        time.Duration
	TelegramLoginTrustedProxyCIDRs []string
	// TrustedProxyCIDRs lists extra reverse-proxy CIDRs trusted by HTTP
	// adapters (admin panel login rate limiting, CustomFragment and Gift Claim
	// client IP resolution). Loopback is always trusted; add the proxy address
	// when nginx runs in another container or host.
	TrustedProxyCIDRs          []string
	TelegramLoginRetention     time.Duration
	TelegramLoginSweepInterval time.Duration
	TelegramLoginSweepBatch    int
	// WalletStateDir is the private state directory for the Layer 230 in-app TON wallet: one 0600 JSON
	// per account (challenge + verified address binding); the directory must have no group/other permissions.
	// Empty disables the wallet, in which case wallet.* returns WALLET_UNAVAILABLE.
	WalletStateDir string
	// WalletInternalTransfers explicitly enables password-authorized ledger transfers.
	WalletInternalTransfers bool
	// WalletKeyFile is the AES-256-GCM master key file for the wallet private key. When missing, a 0600
	// file is generated on first startup; like the MTProto RSA identity key it is a "must back up" file under data/.
	WalletKeyFile string
	// WalletToncenterAPIKey is optional. Empty means the HTTP provider is not
	// configured; when a TON chain is enabled the wallet serves the account reads
	// from the chain, and only then does toncenter.performApiRequest fall back to
	// WALLET_PROVIDER_UNAVAILABLE.
	WalletToncenterAPIKey string
	// OnrampProviders are the configured wallet on-ramp gateways. Empty keeps
	// payments.getOnramp*/createOnrampSession fail-closed.
	OnrampProviders []OnrampProviderConfig
	// TONEnabled switches the wallet from telesrv's fictional nanoton ledger to
	// the real TON blockchain. When false (the default) balances and transfers
	// stay local and offline, exactly as before.
	TONEnabled bool
	// TON is the real-chain configuration (network, lite servers, gas policy).
	// It is validated even while disabled so a typo surfaces at startup, but it
	// is only connected to when TONEnabled is set.
	TON ton.Config
	// TONOffline selects the in-memory chain simulator instead of a live network.
	// It is for development and tests: the wallet runs the full path with no
	// internet connection. Requires TONEnabled.
	TONOffline bool
	// TONAuctionOwnerUserID is the account whose custodial wallet owns the
	// configured name-auction contract (TELESRV_TON_AUCTION_ADDRESS). The
	// reconciler opens and settles auctions from that wallet, so it must be the
	// contract's owner. Zero leaves the escrow unmanaged (no on-chain writes).
	TONAuctionOwnerUserID int64
	// The admin UI's standalone-process config items are kept in the unified config, and cmd/telesrv-admin reads them under the same env names.
	AdminUIAddr     string
	AdminUIPassword string
	AdminUIToken    string
	AdminSessionKey string
	// AdminUIPermissions is the permission set granted to a panel session that
	// authenticated with TELESRV_ADMIN_UI_PASSWORD / _TOKEN. The single entry "*"
	// means "every permission" and is the shipped default, so enabling RBAC never
	// silently locks an operator out of a panel that worked before.
	AdminUIPermissions []string
	// AdminScopedTokens are additional adminapi bearer tokens with a bounded
	// permission set each. They exist so an integration can be given exactly the
	// rights it needs instead of the unrestricted TELESRV_ADMIN_API_TOKEN. Parsed
	// from
	// "name:token:perm1,perm2" entries separated by ';'; a malformed entry, a
	// duplicate name or a duplicate token fails startup rather than silently
	// granting or dropping rights.
	AdminScopedTokens []AdminScopedToken

	// GeoIP* controls resolution of the session country/region text in account.getAuthorizations. The
	// protocol layer has no equivalent of help.requestIpAddress, so without these items configured
	// country/region keeps returning the "Unknown" placeholder text, exactly as before enabling it.
	//
	// GeoIPEndpoints is the failover backend list in order: each element is a URL template containing the
	// {ip} placeholder, the first is primary, and if the previous one finds nothing or is currently
	// unavailable the resolver falls through to the next. An empty list means disabled.
	//
	// A single backend inevitably leaves some sessions showing Unknown; measured in 2026-09 the four
	// providers fail in different ways: reallyfreegeoip.org returns 429 after a few consecutive requests
	// (recovering in ~60s); geojs.io only covers ASN level, and an address like 1.1.1.1 does not even have
	// a country field; hackmyip.com intermittently returns 400; ipapi.is returns is_bogon for reserved
	// ranges. So caching and the circuit breaker are necessities rather than optimizations; lowering
	// CacheTTL or NegativeTTL markedly raises the rate-limit probability.
	GeoIPEndpoints          []string
	GeoIPTimeout            time.Duration
	GeoIPConcurrency        int
	GeoIPCacheTTL           time.Duration
	GeoIPNegativeTTL        time.Duration
	GeoIPCacheSize          int
	GeoIPRateLimitThreshold int
	GeoIPRateLimitCooldown  time.Duration
	GeoIPDownThreshold      int
	GeoIPDownCooldown       time.Duration

	// PostgresDSN is the PostgreSQL connection string persisting business data (auth_key / user / authorization, etc.).
	// Its dependencies are started by deploy/docker-compose.yml; see docs/persistence-layer.md for the responsibility split.
	PostgresDSN string
	// PostgresMaxConns is the pgxpool maximum connection count. <=0 uses the pgx default (max(4, NumCPU), small for production).
	// It must cover send transactions + outbox worker concurrency + RPC reads; too small queues under high concurrency (showing up as tail-latency spikes).
	PostgresMaxConns int
	// PostgresMinConns is the number of pgxpool connections pre-warmed at startup, reducing connection-establishment wait for TDesktop's cold-start concurrent RPCs.
	PostgresMinConns int
	// RedisAddr is the Redis address for high-frequency volatile state (verification codes, rate-limit counters, update queues).
	RedisAddr string
	// RedisPassword is the Redis password; empty by default in development.
	RedisPassword string
	// RedisDB is the Redis logical database number.
	RedisDB int

	// DevAuthCode is the fixed development verification code; production SMS/anti-fraud is out of current scope.
	DevAuthCode string
	// AllowInsecureDevelopmentAuth explicitly opts into the fixed development
	// verification code (PhoneCodeDeliveryProvider=development). Without it the
	// server refuses to start in that mode, and production configuration mode
	// always refuses it.
	AllowInsecureDevelopmentAuth bool
	// AuthCodeTTL is the validity period of the login/register/email verification code.
	AuthCodeTTL time.Duration
	// PhoneCodeLength is the length of the SMS verification code generated when an external provider is used. The
	// development provider keeps using DevAuthCode as-is and is unaffected by this field.
	PhoneCodeLength int
	// AuthCodeMaxAttempts is the maximum number of wrong attempts for the same phone_code_hash / email verification code.
	// Once the limit is reached the code is invalidated immediately and the user must resend.
	AuthCodeMaxAttempts int
	// AuthCodePhoneRateLimit / AuthCodeAuthKeyRateLimit rate-limit unauthorized code issuance separately by
	// normalized phone-number digest and by the connection's actual raw auth_key. Both dimensions share
	// AuthCodeRateWindow; <=0 disables the corresponding dimension. The phone number enters the rate-limit key
	// only as a SHA-256 digest; the plaintext must never be written to a Redis key or a log.
	AuthCodePhoneRateLimit   int
	AuthCodeAuthKeyRateLimit int
	AuthCodeRateWindow       time.Duration
	// LoginEmailEnable enables email verification-code delivery in the phone login flow.
	LoginEmailEnable bool
	// When LoginEmailRequireSetup is true, a new phone number signing up without a login email must verify one before the account is created. Existing accounts are never forced through a pre-authentication setup step; after proving phone OTP they can set a login email from the signed-in account flow.
	LoginEmailRequireSetup bool
	// LoginEmailCodeLength is the email verification-code length.
	LoginEmailCodeLength int
	// WelcomeMessagePhoneTemplate/WelcomeMessageEmailTemplate are the fallback templates for the 777000 welcome message
	// after a successful login (sent each time a phone/email login completes) -- effective only when the admin panel
	// has not set an override in internal/identity.Store (see domain.ResolveWelcomeMessageTemplate). They support the
	// {{server_name}} placeholder; the default is domain.DefaultWelcomeMessage{Phone,Email}Template.
	WelcomeMessagePhoneTemplate string
	WelcomeMessageEmailTemplate string
	// LoginCodeMessageTemplate is the fallback template for the 777000 login-code delivery message (the login code is
	// channel-independent and singular, see domain.ResolveLoginCodeMessageTemplate), effective only when the admin
	// panel has not set an override in internal/identity.Store. It supports {{server_name}} and requires the {{code}}
	// placeholder to appear exactly once; the default is domain.DefaultLoginCodeMessageTemplate.
	LoginCodeMessageTemplate string
	// PhoneCodeDeliveryProvider selects the delivery method for ordinary login/registration and number-change codes:
	// development keeps the fixed code and 777000 app-code; webhook uses a random SMS code.
	PhoneCodeDeliveryProvider string
	// NewsFeed is the News feed availability published to clients as the app-config news_feed key and enforced
	// server-side on feed.* and channels.joinChannel for_news: enabled (every account), premium (active Premium
	// subscribers only) or disabled (off for everyone). Leave unset for the enabled default; an unrecognised
	// value is rejected by Load (and, defensively, resolved to disabled by the serving paths).
	NewsFeed domain.NewsFeedMode
	// SIMBind enables the Layer 237 account SIM-bind family. It is off by default:
	// this deployment has no telephony backend, so a bind verifies the fixed
	// development code, and enabling it lets any authenticated session claim the
	// per-account SIM state. Turn it on only for development/testing.
	SIMBind bool
	// SIMBindProjectPrimary additionally allows a successful bind to project
	// authorization.sim_bind_primary onto the binding session. It requires a real
	// verification channel; with the development code it stays off by default so a
	// well-known code cannot claim the primary-SIM authorization flag.
	SIMBindProjectPrimary bool
	// EmailCodeDeliveryProvider selects the delivery method for the login email and email setup/change.
	EmailCodeDeliveryProvider string
	// OTPWebhook* define the endpoint, HMAC secret and request timeout of the fixed v1 webhook protocol.
	OTPWebhookURL     string
	OTPWebhookSecret  string
	OTPWebhookTimeout time.Duration
	// ASRURL/ASRTimeout point at the local ASR HTTP backend (whisper-server's /inference).
	// If URL is empty speech-to-text is unavailable and messages.transcribeAudio returns TRANSCRIPTION_FAILED explicitly.
	ASRURL     string
	ASRTimeout time.Duration
	// SMTP* is the outbound email config used when email provider=smtp.
	SMTPHost     string
	SMTPPort     int
	SMTPUsername string
	SMTPPassword string
	SMTPFrom     string
	SMTPFromName string
	SMTPTLSMode  string
	SMTPTimeout  time.Duration
	// MapboxToken is the access token the server uses to proxy map thumbnails (upload.getWebFile) to the Mapbox
	// Static Images API; empty disables the proxy and falls back to a deterministic placeholder image. The client
	// location-picker token is delivered via appConfig `tdesktop_config_map` (same-origin runtime config).
	MapboxToken string
	// MapTileCacheDir is the disk cache directory for fetched map thumbnails (ensuring byte-identical part resume + controlling quota consumption).
	MapTileCacheDir string
	// ExternalMediaEnable controls whether external-link media fetching is enabled (inputMediaPhoto/DocumentExternal).
	// On by default: the server SSRF-safely fetches the user URL and mints a Photo/Document (with SSRF protection/size/rate limiting).
	ExternalMediaEnable bool
	// ExternalMediaMaxBytes is the response-body upper bound for a single external fetch; <=0 uses the default 10MB.
	ExternalMediaMaxBytes int64
	// ExternalMediaRatePerMin is the global per-minute external-fetch limit (to prevent amplification attacks); <=0 uses the default.
	ExternalMediaRatePerMin int
	// WebPagePreviewEnable controls whether link-preview fetching is enabled (messages.getWebPagePreview / attaching a card on send).
	// On by default: the server SSRF-safely fetches URLs inside messages, parses OG/Twitter/title metadata and mints the preview card.
	WebPagePreviewEnable bool
	// WebPagePreviewMaxBytes is the response-body upper bound for a single link-preview fetch (shared by HTML and preview image); <=0 uses the default 5MB.
	WebPagePreviewMaxBytes int64
	// WebPagePreviewRatePerMin is the global per-minute link-preview fetch limit; <=0 uses the default. One parse makes at most 2 upstream requests.
	WebPagePreviewRatePerMin int
	// LangPackSeedDir is the TDesktop language-pack .strings seed directory.
	LangPackSeedDir string
	// OfficialGiftsDir is the read-only official gift snapshot directory generated by cmd/giftfetch.
	OfficialGiftsDir string
	// StarGiftTONStartingGrant is the nanoton granted on the first access to telesrv's internal TON ledger.
	// That ledger is used only by the self-hosted server gift flow and connects to no external blockchain.
	StarGiftTONStartingGrant int64
	// BlobBackendKind selects the single permanent blob backend: localfs (default) or s3.
	BlobBackendKind string
	// BlobDir is the localfs permanent media root directory. s3 mode does not fall back to reading from here.
	BlobDir string
	// BlobStagingDir is the local temp upload-part and write-spool root for s3 mode;
	// it is not a permanent backend, and media is stored only in S3 once successfully assembled.
	BlobStagingDir string
	// S3* configures the MinIO/AWS S3-compatible permanent backend. endpoint has no URL scheme;
	// the access key/secret have no defaults, and CreateBucket is off by default.
	S3Endpoint        string
	S3Region          string
	S3Bucket          string
	S3AccessKeyID     string
	S3SecretAccessKey string
	S3UseSSL          bool
	S3PathStyle       bool
	S3CreateBucket    bool
	// StorageLowSpaceGuardEnable enables both the local filesystem reserve and,
	// when configured, the S3 tracked-byte budget. A successful initial capacity
	// snapshot is required before the service starts accepting writes.
	StorageLowSpaceGuardEnable  bool
	StorageMinFreeBytes         int64
	StorageMaxTotalBytes        int64
	StorageUsageRefreshInterval time.Duration
	// Abuse-hardening policies (see docs/abuse-hardening.md).
	//
	// FrozenAccountPolicy is "ban" (default: a frozen account is refused on every
	// login path and every RPC) or "readonly" (Telegram-style read-only freeze).
	FrozenAccountPolicy string
	// StorageOpaqueUploadPolicy is block|log|off for uploads whose bytes have no
	// recognized structure and look statistically random (client-side ciphertext).
	StorageOpaqueUploadPolicy string
	// StorageEncryptedContainerPolicy is block|log|off for recognized encrypted
	// containers (password-protected archives, openssl/age/PGP/KeePass).
	StorageEncryptedContainerPolicy string
	// ChatTextPolicy is block|log|off for plain message text carrying the
	// encryption-tool markers or bare public keys.
	ChatTextPolicy string
	// ContentPolicyAutoReport files automatic moderation reports for blocked
	// content-policy hits.
	ContentPolicyAutoReport bool
	// StickerSeedDir is the reaction / sticker asset seed directory (imported into documents/sticker_sets + blob).
	StickerSeedDir string
	// GifSeedDir is an optional bounded .gif/.mp4 drop directory for @gif.
	GifSeedDir string
	// StickerSeedMaxSets limits the number of regular sticker sets imported (avoiding importing too many packs at startup); <=0 means unlimited.
	StickerSeedMaxSets int
	// PremiumPromoSeedDir is the export directory for help.getPremiumPromo videos and thumbnails.
	// A missing directory keeps the video-less compatibility response; a present directory with invalid content fails startup.
	PremiumPromoSeedDir string
	// IdentityDir holds the admin-editable server identity (name/description in identity.json, icon.<ext>
	// icon) -- see internal/identity. It is written by the cmd/telesrv-admin panel and read live before each
	// use by cmd/telesrv, so edits take effect immediately with no server restart.
	IdentityDir string
	// BusinessAIProvider controls the server-side Business automation reply generator.
	// An empty value/"echo" echoes the triggering private text, used to exercise the downstream AI provider
	// chain; "template" uses the quick reply template.
	BusinessAIProvider string
	// AIEnabled controls the client input-box AI rewrite/polish capability; when off, getTones returns an empty set to hide the entry point.
	AIEnabled bool
	// AIProviders is the compose AI provider chain, tried in order; local by default and does not leave the network.
	AIProviders []AIProviderConfig
	// AITimeout is the total timeout for a single provider call.
	AITimeout time.Duration
	// AIRateLimit/AIRateWindow is the account-level compose AI rate limit.
	AIRateLimit  int
	AIRateWindow time.Duration
	// When AIPrivacyLogContent is false, logs record only length/provider/status, not user input or generated text.
	AIPrivacyLogContent bool
	// Translation* controls messages.translateText. Remote provider credentials
	// are reused from AIProviders; TranslationProviders optionally selects names
	// from that list. The deterministic local provider is never used.
	TranslationEnabled    bool
	TranslationProviders  []string
	TranslationTimeout    time.Duration
	TranslationRateLimit  int
	TranslationRateWindow time.Duration
	// TempKeyResolveCacheMaxEntries is the Router temp→perm resolution cache capacity.
	TempKeyResolveCacheMaxEntries int
	// TempKeyResolveCacheTTL is the in-process re-verification period for a positive temp→perm binding. A successful
	// bind projects the committed mapping, and revoke/destroy invalidates exactly; the TTL is a fallback for
	// cross-process or exceptional paths.
	TempKeyResolveCacheTTL time.Duration
	// ReadModelVersionCacheMaxEntries is the in-process LRU capacity for durable read-model hashes. It is
	// updated/invalidated by the unified NOTIFY stream; on reaching the limit entries are only evicted one by
	// one, never the whole table cleared.
	ReadModelVersionCacheMaxEntries int
	// ReadModelVersionBatch* bounds synchronous cross-request batching for exact
	// cache misses. Each caller still waits for its complete durable hash set;
	// errors never fall back to independent PostgreSQL reads.
	ReadModelVersionBatchMaxKeys int
	ReadModelVersionBatchWait    time.Duration
	ReadModelVersionBatchQueue   int
	ReadModelVersionBatchTimeout time.Duration
	// AuthKeyGetBatch* bounds synchronous first-frame auth-key lookup/touch
	// batching. Every accepted connection waits for its durable activity lease;
	// queue/query failures close that connection rather than bypassing the batcher.
	AuthKeyGetBatchMax     int
	AuthKeyGetBatchWait    time.Duration
	AuthKeyGetBatchQueue   int
	AuthKeyGetBatchTimeout time.Duration
	// ContactReverseBatch* bounds synchronous exact owner->viewer relationship
	// batching for privacy projection. It never broadens pairs or falls back to
	// per-request PostgreSQL reads when overloaded.
	ContactReverseBatchMaxPairs int
	ContactReverseBatchWait     time.Duration
	ContactReverseBatchQueue    int
	ContactReverseBatchTimeout  time.Duration
	// ContactSnapshotCacheMaxViewers bounds owner contact-list and personal-photo
	// snapshots independently. Both use exact-viewer LRU eviction.
	ContactSnapshotCacheMaxViewers int
	// ProfilePhotoCache* bounds the owner-only profile/fallback ref LRU. Exact
	// profile_photo NOTIFY is primary freshness; TTL is only a missed-event guard.
	ProfilePhotoCacheMaxEntries int
	ProfilePhotoCacheTTL        time.Duration
	// PeerIdentityCacheMaxEntries is the capacity of the merged peer username/third-party
	// verification viewer-independent versioned LRU.
	PeerIdentityCacheMaxEntries int
	// DialogPrivatePeerCache* controls the private getPeerDialogs structural fact cache; the channel
	// projection is carried by the separate ChannelDialogCache and must not be duplicated in the Service.
	DialogPrivatePeerCacheMaxEntries int
	DialogPrivatePeerCacheMaxBytes   int64
	// DialogDraftCache* controls the cloud-draft positive/negative cache validated against the dialog_light version.
	DialogDraftCacheMaxEntries int
	DialogDraftCacheMaxBytes   int64
	// UserProjectionFactCacheMaxEntries is the entry limit for each of the two LRs for freeze and
	// collectible-phone viewer-independent durable facts.
	UserProjectionFactCacheMaxEntries int
	// StoryActivePeerCacheMaxEntries controls the shared active-story candidate; the hidden
	// preference is cached as a per-viewer sparse set and is bounded by both an entry limit and an
	// estimated-byte limit.
	StoryActivePeerCacheMaxEntries int
	StoryHiddenListCacheMaxEntries int
	StoryHiddenListCacheMaxBytes   int64
	// DialogListSnapshotCache* controls the materialized owner dialog working set. The entry count and
	// the total header-equivalent weight are bounded together, so 10k owners or a single very large
	// account cannot push the heap to unbounded size.
	DialogListSnapshotCacheMaxEntries int
	DialogListSnapshotCacheMaxHeaders int64
	DialogListSnapshotCacheTTL        time.Duration
	// DialogListSnapshotRedisTTL controls the cross-process, version-addressed
	// materialized owner snapshot lifetime. Correctness comes from durable read-model
	// generations rather than this TTL.
	DialogListSnapshotRedisTTL time.Duration
	// ActiveChannelIDs* controls the session-readiness owner membership page.
	// L1 and Redis share the exact durable-generation/page identity; Redis miss
	// uses a bounded synchronous multi-owner PostgreSQL batch.
	ActiveChannelIDsCacheMaxEntries int
	ActiveChannelIDsCacheTTL        time.Duration
	ActiveChannelIDsRedisTTL        time.Duration
	ActiveChannelIDsBatchMax        int
	ActiveChannelIDsBatchWait       time.Duration
	ActiveChannelIDsBatchQueue      int
	ActiveChannelIDsBatchTimeout    time.Duration
	// LayerAdvanceBatch* bounds synchronous PostgreSQL batching of distinct
	// raw-session same-Layer watermark advances. Every selector remains an
	// independent durable input and waits for its batch result before admission.
	LayerAdvanceBatchMax     int
	LayerAdvanceBatchWait    time.Duration
	LayerAdvanceBatchQueue   int
	LayerAdvanceBatchTimeout time.Duration
	// BootstrapReadyBatch* bounds synchronous post-response readiness marking.
	// Every accepted selector waits for the shared PostgreSQL result; this is
	// not an asynchronous or best-effort delivery path.
	BootstrapReadyBatchMax     int
	BootstrapReadyBatchWait    time.Duration
	BootstrapReadyBatchQueue   int
	BootstrapReadyBatchTimeout time.Duration
	// PresenceLastSeenBatch* bounds the coalescing asynchronous lifecycle
	// presence writer. Explicit account.updateStatus is not batched.
	PresenceLastSeenBatchMax     int
	PresenceLastSeenBatchWait    time.Duration
	PresenceLastSeenBatchQueue   int
	PresenceLastSeenBatchTimeout time.Duration
	PresenceLastSeenDrainTimeout time.Duration

	// ChannelRowCacheMaxEntries is the in-process "shared channel row" cache capacity (channelID→domain.Channel).
	// It is invalidated live by channels-table LISTEN/NOTIFY triggers (strong consistency, zero TTL). <=0 disables the cache and listener.
	ChannelRowCacheMaxEntries int
	// ChannelTopMessageCacheMaxEntries is the shared cache capacity for the channel message at the top of a dialog.
	// The viewer's read/reaction overlay does not enter the cache; channel_base events invalidate per channel.
	ChannelTopMessageCacheMaxEntries int
	// ChannelMemberCacheMaxEntries is the channel member/access-state read-model cache capacity ((channelID,userID)→member).
	// It is invalidated live by the unified read_model_versions notification. <=0 disables the cache.
	ChannelMemberCacheMaxEntries int
	// ChannelDialogCacheMaxEntries is the channel dialog read-projection cache capacity ((viewerUserID,channelID)→dialog).
	// It is invalidated live by the unified channel_base/channel_member/dialog_light notification. <=0 disables the cache.
	ChannelDialogCacheMaxEntries int
	// ChannelDifferenceCache* controls the viewer-independent difference base-page working set.
	// Bounded by both entry count and estimated bytes; the TTL is only an out-of-band write-safety fallback, while
	// normal correctness is guaranteed by channel_base/channel_difference_base notifications and a stable facet key.
	ChannelDifferenceCacheMaxEntries int
	ChannelDifferenceCacheMaxBytes   int64
	ChannelDifferenceCacheTTL        time.Duration
	// ChannelBoostCacheMaxEntries is the channel boost read-model cache capacity, covering two projections: the
	// current user's SelfBoostsApplied and the channel's total active boost count. It is invalidated exactly when
	// channel_boost_slots is written, with TTL as a natural-expiry fallback. <=0 disables the cache.
	ChannelBoostCacheMaxEntries int
	// ChannelBoostCacheTTL is the maximum staleness window of the boost read projection when no write-side notification is received.
	ChannelBoostCacheTTL time.Duration

	// OutboxWorkers is the number of concurrent outbox workers. Users are first stably hashed to a fixed logical
	// shard, and each shard belongs to only one worker, so raising the worker count does not break pts ordering
	// for the same user.
	OutboxWorkers int
	// OutboxBatch is the maximum number of rows a transactional outbox worker claims per iteration.
	// Larger raises throughput and increases per-batch PG/push pressure; smaller reduces latency jitter. See docs/message-module.md for the accompanying load test.
	OutboxBatch int
	// OutboxInterval is the polling interval between two claims by an outbox worker.
	OutboxInterval time.Duration
	// OutboxLeaseTimeout is the duration after which a 'dispatching' row is deemed lease-expired and may be
	// re-claimed by another worker. It must exceed the per-batch delivery time, otherwise pushes will be
	// duplicated; too large and backlog recovery after a worker crash becomes slow.
	OutboxLeaseTimeout time.Duration
	// OutboxPoisonRetention is the quarantine window for a terminal failed outbox head. During the window
	// last_error is kept for troubleshooting, and on expiry only the online delivery task is deleted; the durable
	// user_update_events are still retained, and the client can recover via updates.getDifference.
	OutboxPoisonRetention time.Duration
	// OutboxPoisonCleanupInterval cleans up terminal failed heads independently of the big-table retention cycle,
	// preventing one deterministic bad event from long freezing the online delivery lane for higher pts of the same account.
	OutboxPoisonCleanupInterval time.Duration
	// OutboundPushTimeout is the maximum time a best-effort updates push waits for the outbound queue to accept it.
	OutboundPushTimeout time.Duration
	// PushEnabled turns on device push notifications. When false (the default)
	// account.registerDevice/unregisterDevice stay no-ops and no device token is
	// stored, so a deployment that never opts in behaves exactly as before push
	// support existed. The FCM/APNs sender settings are read only when this is true.
	PushEnabled bool
	// PushAlways pushes every new message even when the recipient has a live
	// session. Off by default: an online client would then receive both the
	// in-app update and a push.
	PushAlways bool
	// PushHideText drops the message body (keeping the sender/chat title) from the
	// plaintext relays (Bark, ntfy). FCM and web push seal the payload with the
	// device secret, so they always carry the text.
	PushHideText bool
	// PushFCMServiceAccountFile is the Firebase service-account JSON path. When
	// empty, device tokens are still stored when PushEnabled, but no push is sent.
	PushFCMServiceAccountFile string
	// PushFCMProjectID overrides the service account's project_id.
	PushFCMProjectID string
	// PushFCMTokenURL overrides the OAuth2 token endpoint (tests/proxies).
	PushFCMTokenURL string
	// PushFCMScope overrides the OAuth2 scope.
	PushFCMScope string
	// PushDebounce coalesces a burst of outbox events into one push per user.
	PushDebounce time.Duration
	// PushSendTimeout bounds one provider HTTP request.
	PushSendTimeout time.Duration
	// PushWebPushVAPIDPrivateKey/PublicKey configure web push (token_type 10).
	// The public key must equal the web client's VITE_PUSH_SERVER_KEY; both are
	// base64url. Empty disables web push.
	PushWebPushVAPIDPrivateKey string
	PushWebPushVAPIDPublicKey  string
	// PushWebPushSubject is the VAPID "sub" claim (e.g. mailto:admin@example.com).
	PushWebPushSubject string
	// PushWebPushTTL is the web push TTL in seconds.
	PushWebPushTTL int
	// PushBarkServer is a self-hosted Bark server base URL (e.g.
	// https://bark.example.com). Empty disables Bark (token_type 14).
	PushBarkServer string
	// PushBarkSound/PushBarkGroup are defaults overridable by the token.
	PushBarkSound string
	PushBarkGroup string
	// PushNtfyServer is a self-hosted ntfy base URL (e.g. https://ntfy.example.com).
	// Empty disables ntfy (token_type 15).
	PushNtfyServer string
	// PushNtfyToken is an optional bearer token for a protected ntfy server.
	PushNtfyToken string
	// PushAPNsKeyFile is the Apple token-auth .p8 private key path. Empty
	// disables native APNs (Bark/ntfy remain available for iOS).
	PushAPNsKeyFile string
	// PushAPNsKeyID/TeamID/Topic are the APNs key id, Apple team id and app
	// bundle id (apns-topic).
	PushAPNsKeyID  string
	PushAPNsTeamID string
	PushAPNsTopic  string
	// PushAPNsBaseURL overrides https://api.push.apple.com (tests/proxies).
	PushAPNsBaseURL string
	// SendRateLimit is the number of messages allowed per account-level send window; <=0 disables send rate limiting.
	SendRateLimit int
	// SendRateWindow is the send rate-limit window.
	SendRateWindow time.Duration
	// CatchupRateLimit is the number of difference-class catch-up RPCs (getChannelDifference / getPeerDialogs)
	// allowed per user per window; <=0 disables it (fan-out design Phase 2 / §10.3, unblocking full-speed
	// large-group nudge as a prerequisite).
	CatchupRateLimit int
	// CatchupRateWindow is the catch-up rate-limit window.
	CatchupRateWindow time.Duration
	// SRPRateLimit bounds 2FA password verification RPCs per user (per auth key while pre-auth); <=0 disables.
	SRPRateLimit int
	// SRPRateWindow is the sliding window for SRPRateLimit.
	SRPRateWindow time.Duration
	// WithdrawalRateLimit bounds star-gift and Stars revenue withdrawal RPCs per user; <=0 disables.
	WithdrawalRateLimit int
	// WithdrawalRateWindow is the sliding window for WithdrawalRateLimit.
	WithdrawalRateWindow time.Duration
	// PaymentRateLimit bounds money-moving payments.* RPCs (forms, transfers, offers, bids, upgrades, crafting) per user; <=0 disables.
	PaymentRateLimit int
	// PaymentRateWindow is the sliding window for PaymentRateLimit.
	PaymentRateWindow time.Duration
	// ClaimAPIRateLimit bounds the claim Mini App proof/mint/admin API per client IP; <=0 disables.
	ClaimAPIRateLimit int
	// ClaimAPIRateWindow is the sliding window for ClaimAPIRateLimit.
	ClaimAPIRateWindow time.Duration
	// ClaimWithdrawRateLimit bounds the claim Mini App withdrawal/SRP password API per client IP; <=0 disables.
	ClaimWithdrawRateLimit int
	// ClaimWithdrawRateWindow is the sliding window for ClaimWithdrawRateLimit.
	ClaimWithdrawRateWindow time.Duration
	// ChannelNudgeMaxTargets is the target limit for one fan-out >cap nudge; <=0 uses the built-in default.
	ChannelNudgeMaxTargets int
	// UpdateEventRetention is the durable update log retention period; only events already covered by the watermark/state are cleaned up.
	UpdateEventRetention time.Duration
	// BotAPIUpdateRetention is the maximum retention period of the bot_api_updates delivery queue (official Bot API semantics, 24h);
	// acknowledged rows are additionally reclaimed earlier under a fixed short grace period (performance audit H1).
	BotAPIUpdateRetention time.Duration
	// OrphanAuthKeyRetention is the minimum retention period for an auth key created by the handshake but with no
	// authorization/temp binding/active connection. After expiry it is reclaimed by a bounded GC; a client receiving
	// -404 will rebuild the key.
	OrphanAuthKeyRetention time.Duration
	// RetentionInterval is the run interval of the retention worker.
	RetentionInterval time.Duration
	// RetentionBatch is the maximum number of rows deleted in one retention pass.
	RetentionBatch int
	// StatsRetention bounds stats-only history (daily channel rollups, expired
	// rollup leases, and poll vote events). It must exceed the maximum
	// current+previous channel stats query window.
	StatsRetention time.Duration
	// UploadPartTTL is the retention period for unassembled upload parts.
	UploadPartTTL time.Duration
	// UploadPartGCInterval is the run interval of the upload_parts GC worker.
	UploadPartGCInterval time.Duration
	// UploadPartGCBatch is the maximum number of rows deleted in one upload_parts GC pass.
	UploadPartGCBatch int
	// UploadInFlightMaxBytes is the byte limit for a single user's unassembled upload parts; <=0 means unlimited.
	UploadInFlightMaxBytes int64
	// UploadInFlightMaxParts is the row limit for a single user's unassembled upload parts; <=0 means unlimited.
	UploadInFlightMaxParts int
	// UploadInFlightMaxFiles is the limit on the number of a single user's unassembled file_ids; <=0 means unlimited.
	UploadInFlightMaxFiles int

	// CallRingTimeout is the server-side fallback timeout for a private call (ringing/Accepted hanging), sharing
	// the same source as the callRingTimeoutMs delivered to clients (compat/tdesktop/config.go, 90000ms).
	CallRingTimeout time.Duration
	// CallTombstoneTTL is the retention period for a terminal call tombstone (the absorption window for idempotent/late RPCs).
	CallTombstoneTTL time.Duration
	// CallMaxActivePerUser is the limit on a single user's concurrent non-terminal calls.
	CallMaxActivePerUser int
	// CallRegistryMaxEntries is the global hard limit of the in-process call registry.
	CallRegistryMaxEntries int
	// CallSignalingMaxBytes is the per-payload limit for phone.sendSignalingData.
	CallSignalingMaxBytes int
	// CallSignalingRate is the per-second signaling-forward limit for a single call (excess is silently dropped).
	CallSignalingRate int
	// CallExpiryInterval is the polling interval of the call-timeout fallback dispatcher.
	CallExpiryInterval time.Duration

	// PremiumGrantMonths is the number of Premium months granted by default to a newly registered account; 0 disables the grant.
	// The one-time grant to existing accounts is backfilled by migration 0094 and is unaffected by this setting.
	PremiumGrantMonths int
	// AutoSubscribeChannels lists the channel IDs every newly registered account joins automatically
	// (TELESRV_AUTOSUBSCRIBE_CHANNELS, comma-separated). Empty disables the hook. Existing accounts are
	// never retroactively joined by the server; scripts/fixsubscribe.sh (cmd/subscribebackfill) does that.
	AutoSubscribeChannels []int64
	// PremiumBotUsername is the public username advertised in app config and
	// Premium deep links. The reserved bot id remains stable.
	PremiumBotUsername string
	PremiumBotUserID   int64
	// PremiumPlans is the authoritative Stars catalog. Each entry carries a
	// fixed month count, exact duration in days and Stars price.
	PremiumPlans []domain.PremiumPlan

	// PasskeyRPID is the passkey (WebAuthn) relying-party id (domain). The server validates
	// authData.rpIdHash against it; on a real device via Android CredentialManager it must match the public
	// domain hosting assetlinks.json (see docs). Any stable value works for local/software-authenticator
	// verification.
	PasskeyRPID string
	// PasskeyAllowedOrigins is the allowed WebAuthn origin allowlist; empty allows only the
	// configured RPID origin (https://<rpID>, or localhost http for development). Platform
	// origins such as android:apk-key-hash must be listed explicitly.
	PasskeyAllowedOrigins []string
	// StarsStartingGrant is the starting balance of the local Stars ledger (granted lazily on first read, the
	// granted boolean is idempotent, covering new and old accounts with no backfill migration); 0 disables the automatic grant.
	StarsStartingGrant int64
	// StartingGrantPepperFile is the raw 32-byte HMAC pepper that locks the
	// one-time starting grants to one account per signup address. Generated on
	// first boot when missing (like the RSA key); losing it only resets the lock.
	StartingGrantPepperFile string
	// StartingGrantMaxPerAddress is the most one-time starting grants one
	// address (IPv4 host or IPv6 /64) may receive per StartingGrantWindow;
	// 0 disables the address lock.
	StartingGrantMaxPerAddress int
	// StartingGrantWindow is the rolling period StartingGrantMaxPerAddress
	// applies to.
	StartingGrantWindow time.Duration
	// PremiumSweepInterval is the polling interval of the Premium-expiry sweeper. Premium delivery correctness is
	// derived live from the read path; the sweeper only cleans up expired rows and pushes updateUser notifications.
	PremiumSweepInterval time.Duration
	// PremiumSweepBatch is the maximum number of rows cleaned up in one expiry pass.
	PremiumSweepBatch int
	// StarGiftSweepInterval drives offer expiry/refunds, auction rounds and their
	// durable notification/delivery outboxes. It is entirely server-local.
	StarGiftSweepInterval time.Duration
	// StarGiftSweepBatch bounds rows/aggregates claimed by one sweep.
	StarGiftSweepBatch               int
	StarGiftTransferStars            int64
	StarGiftDropOriginalDetailsStars int64
	StarGiftOfferMinStars            int
	StarGiftStarsProceedsPermille    int
	StarGiftTONProceedsPermille      int
	StarGiftExportDelay              time.Duration
	StarGiftTransferDelay            time.Duration
	StarGiftResellDelay              time.Duration
	StarGiftCraftDelay               time.Duration
	StarGiftCraftChancePermille      int

	// RatingEnabled controls the local admin-only composite account rating.
	// Disabled keeps every local projection empty and refuses rating writes; no
	// client-facing Telegram field changes in either mode.
	RatingEnabled bool
	// RatingPendingDelay is how long a rating increase stays parked as a pending
	// local score before it becomes the visible admin level. A decrease is
	// always applied immediately: a penalty must not sit behind a delay.
	// 0 applies every change immediately.
	RatingPendingDelay time.Duration
	// RatingRecomputeInterval / RatingRecomputeBatch drive the background
	// recompute worker. The rating derives from signals owned by other
	// subsystems, so freshness is a worker property, not a write-path one.
	RatingRecomputeInterval time.Duration
	RatingRecomputeBatch    int
	// RatingStaleAfter is the projection age after which the worker recomputes a
	// user.
	RatingStaleAfter time.Duration
	// Rating weights are the integer composite formula. Defaults mirror
	// domain.DefaultAccountRatingWeights() exactly, so the shipped behaviour is
	// identical whether or not these keys are set. Every weight is a magnitude:
	// the penalties are subtracted by the domain formula, so all values are
	// non-negative and a negative value fails startup.
	RatingWeightStarsReceivedPermille int64
	RatingWeightStarsSpentPermille    int64
	RatingWeightMessageSent           int64
	RatingWeightAccountAgeDay         int64
	RatingWeightGiftReceived          int64
	RatingWeightModerationCase        int64
	RatingWeightScamPenalty           int64
	RatingWeightFakePenalty           int64
	// RatingActivityCap bounds the activity component so activity alone cannot
	// outweigh Stars and moderation; 0 leaves it uncapped.
	RatingActivityCap int64
	// DonationsEnabled is the master switch for crypto donations (deposit ->
	// Stars). OFF by default, and that default is the point: the feature takes
	// custody of real funds (a BIP39 mnemonic in the database, encrypted with a
	// locally-managed key) and dials third-party chain endpoints, so neither
	// should happen to a deployment that never asked for it. Turning it on
	// provisions the wallet and starts a watcher per enabled chain; each chain
	// still has to be enabled separately in the admin panel.
	DonationsEnabled bool
	// DonationWalletKeyPath is where the crypto donations AES-256-GCM
	// encryption key lives on disk -- generated automatically the first time
	// donations are enabled, same pattern as RSAKeyPath. Losing this file
	// means losing the wallet: the encrypted seed in the database cannot be
	// decrypted without it. See docs/donations.md.
	DonationWalletKeyPath string
	// DonationWalletKey, if set, overrides DonationWalletKeyPath with a
	// literal 64-hex-char key instead of reading/generating a local file --
	// for an operator who wants to supply their own (e.g. from a secrets
	// manager) rather than let the server manage a key file.
	DonationWalletKey string
	// DonationPollInterval is how often each enabled chain's watcher polls
	// for new blocks.
	DonationPollInterval time.Duration
	// VerificationEnabled controls official platform verification: the @verifybot
	// application flow and the panel's review queue. Disabled refuses every
	// verification use case explicitly; already-verified peers keep their badge,
	// because the flag lives on the peer record and is not derived from this
	// feature being on.
	VerificationEnabled bool
	// VerificationAllowUserTargets opts plain user accounts in as verification
	// subjects. Off by default: the official process verifies a public presence
	// (bot, public channel, public supergroup), and a private account has nothing
	// to check.
	VerificationAllowUserTargets bool
	// VerificationRejectCooldown is how long an applicant must wait before filing
	// the same target again after a rejection. Measured from the decision, so a
	// slow review never shortens it; 0 disables the cooldown.
	VerificationRejectCooldown time.Duration
	// VerificationApplyRateLimit / VerificationApplyRateWindow bound how many
	// applications one applicant may create per window. 0 for either disables the
	// budget.
	VerificationApplyRateLimit  int
	VerificationApplyRateWindow time.Duration
	// VerificationBotRateLimit / VerificationBotRateWindow bound the @verifybot
	// dialog itself (per-applicant command rate), independently of how many
	// applications are actually created.
	VerificationBotRateLimit  int
	VerificationBotRateWindow time.Duration
	// VerificationNotifyInterval / VerificationNotifyBatch drive the applicant
	// notification worker. A decision commits with its outbox row, never with a
	// message send, so delivery cadence is a worker property.
	VerificationNotifyInterval time.Duration
	VerificationNotifyBatch    int
	// ScamProfileWarning / FakeProfileWarning are the first line the server
	// prepends to a peer's About in getFullUser / channels.getFullChannel and
	// the chat-invite preview after an admin flags the peer SCAM/FAKE. Official
	// clients render their own localized badge from the flag, but the badge is
	// easy to miss; this text makes the mark part of the description itself,
	// shown above the owner's own text. Empty keeps built-in English defaults
	// (domain.ModerationProfileWarning). The stored description is never
	// rewritten -- the warning lives only in the read projection.
	ScamProfileWarning string
	FakeProfileWarning string
	// Broadcast worker enumerates all-user campaigns and delivers claimed
	// recipients in bounded batches. Lease permits another instance to recover a
	// claim after a crash; it is not a message timeout.
	BroadcastWorkerInterval   time.Duration
	BroadcastWorkerLease      time.Duration
	BroadcastMaterializeBatch int
	BroadcastDeliveryBatch    int
	// VerificationMaxActivePerUser bounds how many applications one applicant may
	// keep open at once; 0 disables the cap.
	VerificationMaxActivePerUser int

	// BotVerificationEnabled controls THIRD-PARTY bot verification
	// (core.telegram.org/api/bots/verification): a verifier bot marking peers with
	// its own icon and description, projected onto
	// user/channel.bot_verification_icon and botInfo.verifier_settings. It is a
	// different mechanism from VerificationEnabled above -- that one is the
	// operator-granted platform checkmark, and the two never read each other's
	// state.
	//
	// Disabled refuses every third-party mutation (grants, revocations,
	// applications, catalogue edits) while the marks already granted keep
	// projecting: blanking one verifier's badges is what its per-verifier kill
	// switch is for.
	BotVerificationEnabled bool
	// BotVerificationMaxPerVerifier bounds how many peers one verifier bot may
	// mark. Verifier status is granted per deployment rather than earned per peer,
	// so an unbounded verifier would be an unbounded badge printer. 0 disables the
	// service-level bound and leaves only the storage bound
	// (domain.MaxCustomVerificationsPerVerifier), which is also the maximum this
	// key accepts.
	BotVerificationMaxPerVerifier int
	// BotVerificationRequestRateLimit / BotVerificationRequestRateWindow bound how
	// many verification applications one applicant may file per window, across all
	// verifier bots. 0 for either disables the budget.
	BotVerificationRequestRateLimit  int
	BotVerificationRequestRateWindow time.Duration

	// CollectibleUsernameURLTemplate is the landing URL recorded on a minted
	// collectible username when the mint request carries no explicit URL.
	// Empty derives <TELESRV_PUBLIC_BASE_URL>/nft/username/<username>; a template
	// may carry the {username} placeholder, and without it the name is appended
	// as the last path segment. No external marketplace is contacted.
	CollectibleUsernameURLTemplate string

	// GroupCallCheckTTL is the expiry threshold for the group-call participant liveness watermark (the client in
	// Connecting state ticks every 4s; from M1 the SFU liveness reporter also refreshes this watermark).
	GroupCallCheckTTL time.Duration
	// GroupCallSweepInterval is the polling interval of the ghost-participant sweeper.
	GroupCallSweepInterval time.Duration
	// GroupCallMaxParticipants is the per-room participant limit (demo scale).
	GroupCallMaxParticipants int

	// When TURNEnable is false, private calls do not deliver a relay (falling back to P1's direct-LAN mode).
	TURNEnable bool
	// TURNUDPPort is the listen port of the embedded TURN/STUN (independent of the SFU port, since both must
	// exclusively consume the STUN traffic on their own sockets). Must be opened in the Windows firewall.
	TURNUDPPort int
	// TURNAdvertiseIP is the client-reachable address written into phoneConnectionWebrtc and relay allocations,
	// falling back by default to SFUAdvertiseIP → AdvertiseIP.
	TURNAdvertiseIP string
	// TURNSecret is the HMAC key for TURN REST credentials; empty means a process-level random one (self-consistent
	// for a single instance, while multi-instance/external coturn must configure the same value explicitly).
	TURNSecret string
	// TURNRelayMinPort/TURNRelayMaxPort bound the UDP port range for relay allocations (the firewall opening range).
	TURNRelayMinPort int
	TURNRelayMaxPort int
	// CallTURNCredentialTTL is the validity period of the TURN credential issued per call.
	CallTURNCredentialTTL time.Duration
	// CallForceRelay forces p2p_allowed=false (for debugging the TURN relay path).
	// Private-call P2P by default is limited to mutual contacts (an rpc-layer hard gate on mutual contacts +
	// phone_p2p defaulting to AllowContacts); this switch forces the whole chain through the relay.
	CallForceRelay bool

	// When LiveStreamEnable is true, the channel RTMP livestream media plane is enabled (embedded RTMP ingest + ffmpeg segmenting).
	LiveStreamEnable bool
	// LiveStreamRtmpAddr is the TCP listen address of RTMP ingest (default ":2400").
	LiveStreamRtmpAddr string
	// LiveStreamRtmpURL is the server address returned to the streaming-side (OBS); empty falls back to rtmp://<AdvertiseIP>:2400/live.
	LiveStreamRtmpURL string
	// LiveStreamFFmpegPath is the ffmpeg executable path (defaults to "ffmpeg" from PATH).
	LiveStreamFFmpegPath string
	// LiveStreamWorkDir is the segmenting temp directory (defaults to the system temp directory).
	LiveStreamWorkDir string
	// LiveStreamSegmentKeep is the number of segment seconds retained in memory per stream (default 32).
	LiveStreamSegmentKeep int

	// When SFUEnable is false, group calls carry only signaling (M0 mode, no media).
	SFUEnable bool
	// SFUUDPPort is the embedded SFU's single UDP port (pion ICE UDPMux). Must be opened in the Windows firewall.
	SFUUDPPort int
	// SFUAdvertiseIP is the client-reachable address written into downstream candidates, falling back to AdvertiseIP by default.
	// ⚠ 127.0.0.1 makes ICE on real devices never connect and produces no RPC error at all (a pure media-plane silent failure).
	SFUAdvertiseIP string
}

// PaymentProviderConfig is one external payment gateway resolved from
// TELESRV_PAYMENT_<NAME>_<FIELD> environment variables. Name is the lowercase
// provider id (for example "yookassa"); Settings maps the lowercased field
// suffix to its value. Every gateway uses this one shape so the configuration
// stays in step with the provider registry.
type PaymentProviderConfig struct {
	Name     string
	Settings map[string]string
}

// AdminScopedToken is one adminapi bearer token restricted to a permission set.
// Name is the audit identity written next to actions performed with the token;
// Permissions is the closed list of rights it carries ("*" means all).
type AdminScopedToken struct {
	Name        string
	Token       string
	Permissions []string
}

type AIProviderConfig struct {
	Name            string
	Kind            string
	BaseURL         string
	APIKey          string
	Model           string
	MaxOutputTokens int
	Temperature     float64
	OmitTemperature bool
	Thinking        string
}

// Load reads configuration from environment variables and an optional config file and fills in defaults. Environment variables take precedence over the config file.
func Load() (Config, error) {
	configMode, err := configModeFromEnv()
	if err != nil {
		return Config{}, err
	}
	ignoredEnvKeys, err := checkUnknownEnv(configMode)
	if err != nil {
		return Config{}, err
	}
	fileEnv, err := loadConfigEnvMode(configMode)
	if err != nil {
		return Config{}, err
	}
	envBoolOr := fileEnv.envBoolOr
	envOr := fileEnv.envOr
	envListOr := fileEnv.envListOr
	envIntOr := fileEnv.envIntOr
	envInt64Or := fileEnv.envInt64Or
	envDurationOr := fileEnv.envDurationOr
	envAllowEmptyOr := fileEnv.envAllowEmptyOr
	if err := validateStrictMTProtoCapacityEnv(fileEnv); err != nil {
		return Config{}, err
	}

	publicBaseURL, err := links.ValidateBaseURL(envOr("TELESRV_PUBLIC_BASE_URL", links.DefaultPublicBaseURL))
	if err != nil {
		return Config{}, fmt.Errorf("TELESRV_PUBLIC_BASE_URL: %w", err)
	}
	customFragmentPublicBaseURL, err := links.ValidateBaseURL(envOr("TELESRV_CUSTOM_FRAGMENT_PUBLIC_BASE_URL", publicBaseURL))
	if err != nil {
		return Config{}, fmt.Errorf("TELESRV_CUSTOM_FRAGMENT_PUBLIC_BASE_URL: %w", err)
	}
	customFragmentABI, err := ton.ParseABIVersion(envAllowEmptyOr("TELESRV_CUSTOM_FRAGMENT_ABI", ""))
	if err != nil {
		return Config{}, fmt.Errorf("TELESRV_CUSTOM_FRAGMENT_ABI: %w", err)
	}
	starGiftClaimPublicBaseURL, err := links.ValidateBaseURL(envOr("TELESRV_STAR_GIFT_CLAIM_PUBLIC_BASE_URL", publicBaseURL))
	if err != nil {
		return Config{}, fmt.Errorf("TELESRV_STAR_GIFT_CLAIM_PUBLIC_BASE_URL: %w", err)
	}
	brandConfig := branding.DefaultConfig()
	brandConfig.ProductName = envOr("TELESRV_BRAND_PRODUCT_NAME", brandConfig.ProductName)
	brandConfig.ProductUsername = envOr("TELESRV_BRAND_PRODUCT_USERNAME", brandConfig.ProductUsername)
	brandConfig.DesktopAppName = envOr("TELESRV_BRAND_DESKTOP_APP_NAME", brandConfig.DesktopAppName)
	brandConfig.AndroidAppName = envOr("TELESRV_BRAND_ANDROID_APP_NAME", brandConfig.AndroidAppName)
	brandConfig.IOSAppName = envOr("TELESRV_BRAND_IOS_APP_NAME", brandConfig.IOSAppName)
	brandConfig.MacOSAppName = envOr("TELESRV_BRAND_MACOS_APP_NAME", brandConfig.MacOSAppName)
	brandConfig.WebAAppName = envOr("TELESRV_BRAND_WEB_A_APP_NAME", brandConfig.WebAAppName)
	brandConfig.WebKAppName = envOr("TELESRV_BRAND_WEB_K_APP_NAME", brandConfig.WebKAppName)
	brandConfig.PremiumName = envOr("TELESRV_BRAND_PREMIUM_NAME", brandConfig.PremiumName)
	brandConfig.StarsName = envOr("TELESRV_BRAND_STARS_NAME", brandConfig.StarsName)
	brandConfig.PublicBaseURL = publicBaseURL
	brandConfig, err = branding.Validate(brandConfig)
	if err != nil {
		return Config{}, fmt.Errorf("brand configuration: %w", err)
	}
	updatePublicURL := strings.TrimSpace(envAllowEmptyOr("TELESRV_UPDATE_PUBLIC_URL", ""))
	if updatePublicURL != "" {
		updatePublicURL, err = links.ValidateBaseURL(updatePublicURL)
		if err != nil {
			return Config{}, fmt.Errorf("TELESRV_UPDATE_PUBLIC_URL: %w", err)
		}
	}
	updateServiceURL := strings.TrimSpace(envOr("TELESRV_UPDATE_SERVICE_URL", updatePublicURL))
	if updateServiceURL != "" {
		updateServiceURL, err = links.ValidateBaseURL(updateServiceURL)
		if err != nil {
			return Config{}, fmt.Errorf("TELESRV_UPDATE_SERVICE_URL: %w", err)
		}
	}
	publicAppScheme, err := links.ValidateAppScheme(envOr("TELESRV_PUBLIC_APP_SCHEME", links.DefaultAppScheme))
	if err != nil {
		return Config{}, fmt.Errorf("TELESRV_PUBLIC_APP_SCHEME: %w", err)
	}
	publicAppLinkBase, err := links.ValidateAppLinkBase(envAllowEmptyOr("TELESRV_PUBLIC_APP_LINK_BASE", ""))
	if err != nil {
		return Config{}, fmt.Errorf("TELESRV_PUBLIC_APP_LINK_BASE: %w", err)
	}
	publicWebBaseURL, err := links.ValidateBaseURL(envOr("TELESRV_PUBLIC_WEB_BASE_URL", links.DefaultWebBaseURL))
	if err != nil {
		return Config{}, fmt.Errorf("TELESRV_PUBLIC_WEB_BASE_URL: %w", err)
	}
	publicAppName, err := links.ValidateAppName(envOr("TELESRV_PUBLIC_APP_NAME", brandConfig.ProductName))
	if err != nil {
		return Config{}, fmt.Errorf("TELESRV_PUBLIC_APP_NAME: %w", err)
	}
	countryCode, err := normalizeDefaultCountryCode(envOr("TELESRV_DEFAULT_COUNTRY_CODE", defaultCountryCode))
	if err != nil {
		return Config{}, fmt.Errorf("TELESRV_DEFAULT_COUNTRY_CODE: %w", err)
	}
	advertiseIP, err := normalizeAdvertiseIP(envOr("TELESRV_ADVERTISE_IP", "127.0.0.1"))
	if err != nil {
		return Config{}, fmt.Errorf("TELESRV_ADVERTISE_IP: %w", err)
	}
	// The composite rating weight defaults are the domain formula's own defaults;
	// see RatingWeight* below.
	defaultRatingWeights := domain.DefaultAccountRatingWeights()
	adminScopedTokens, err := parseAdminScopedTokens(envAllowEmptyOr("TELESRV_ADMIN_SCOPED_TOKENS", ""))
	if err != nil {
		return Config{}, err
	}
	crossCraftUserIDs, err := parsePositiveInt64List(envListOr("TELESRV_STAR_GIFT_CROSS_CRAFT_USER_IDS", nil))
	if err != nil {
		return Config{}, fmt.Errorf("TELESRV_STAR_GIFT_CROSS_CRAFT_USER_IDS: %w", err)
	}
	gramsrvBotChatIDs, err := parsePositiveInt64List(envListOr("TELESRV_GRAMSRV_BOT_CHAT_IDS", nil))
	if err != nil {
		return Config{}, fmt.Errorf("TELESRV_GRAMSRV_BOT_CHAT_IDS: %w", err)
	}
	autoSubscribeChannelIDs, err := parsePositiveInt64List(envListOr("TELESRV_AUTOSUBSCRIBE_CHANNELS", nil))
	if err != nil {
		return Config{}, fmt.Errorf("TELESRV_AUTOSUBSCRIBE_CHANNELS: %w", err)
	}
	premiumBotUsername := strings.TrimPrefix(strings.TrimSpace(envOr("TELESRV_PREMIUM_BOT_USERNAME", "premiumbot")), "@")
	if !domain.ValidBotUsername(premiumBotUsername) {
		return Config{}, fmt.Errorf("TELESRV_PREMIUM_BOT_USERNAME must be a valid username")
	}
	premiumBotUserID := envInt64Or("TELESRV_PREMIUM_BOT_USER_ID", domain.PremiumBotUserID)
	if !domain.ValidPremiumBotUserID(premiumBotUserID) {
		return Config{}, fmt.Errorf("TELESRV_PREMIUM_BOT_USER_ID must be positive and must not collide with another system account")
	}
	premiumPlans, err := parsePremiumPlans(envOr("TELESRV_PREMIUM_PLANS", "3:90:750,6:180:1300,12:365:2400"))
	if err != nil {
		return Config{}, fmt.Errorf("TELESRV_PREMIUM_PLANS: %w", err)
	}
	starsTopupTiers, err := parseStarsTopupTiers(envOr("TELESRV_STARS_TOPUP_TIERS", "1000:99,2500:199,5000:399"))
	if err != nil {
		return Config{}, fmt.Errorf("TELESRV_STARS_TOPUP_TIERS: %w", err)
	}
	paymentProviderConfigs := loadPaymentProviderConfigs(fileEnv)
	tonConfig, tonEnabled, err := parseTONConfig(fileEnv)
	if err != nil {
		return Config{}, err
	}
	tonAuctionOwnerUserID, err := envInt64Strict(fileEnv, "TELESRV_TON_AUCTION_OWNER_USER_ID", 0)
	if err != nil {
		return Config{}, err
	}
	onrampProviders, err := parseOnrampProviders(fileEnv)
	if err != nil {
		return Config{}, err
	}
	newsFeed, err := parseNewsFeedMode(envOr("TELESRV_NEWS_FEED", ""))
	if err != nil {
		return Config{}, err
	}

	cfg := Config{
		ListenAddr:      envOr("TELESRV_LISTEN", "0.0.0.0:2398"),
		WebSocketEnable: envBoolOr("TELESRV_WEBSOCKET_ENABLE", true),
		WebSocketAllowedOrigins: envListOr("TELESRV_WEBSOCKET_ALLOWED_ORIGINS", []string{
			"http://localhost:1234",
			"http://127.0.0.1:1234",
		}),
		// help.getConfig must deliver at least one reconnectable main DC address; a remote deployment must
		// not reuse the loopback default and needs the client's actually reachable IP set explicitly.
		AdvertiseIP:                       advertiseIP,
		RSAKeyPath:                        envOr("TELESRV_RSA_KEY", "data/server_rsa.pem"),
		DC:                                envIntOr("TELESRV_DC", 2),
		DefaultCountryCode:                countryCode,
		StrictDCCheck:                     envBoolOr("TELESRV_STRICT_DC_CHECK", false),
		LogLevel:                          envOr("TELESRV_LOG_LEVEL", "info"),
		LogFormat:                         envOr("TELESRV_LOG_FORMAT", "console"),
		UnknownEnvKeys:                    ignoredEnvKeys,
		ConfigMode:                        configMode,
		VaultAddr:                         envAllowEmptyOr("TELESRV_VAULT_ADDR", ""),
		VaultRole:                         envAllowEmptyOr("TELESRV_VAULT_ROLE", ""),
		VaultNamespace:                    envAllowEmptyOr("TELESRV_VAULT_NAMESPACE", ""),
		VaultCACert:                       envAllowEmptyOr("TELESRV_VAULT_CACERT", ""),
		VaultAuthMount:                    envOr("TELESRV_VAULT_AUTH_MOUNT", "kubernetes"),
		VaultToken:                        envAllowEmptyOr("TELESRV_VAULT_TOKEN", ""),
		VaultTokenFile:                    envAllowEmptyOr("TELESRV_VAULT_TOKEN_FILE", ""),
		VaultSecretPath:                   envOr("TELESRV_VAULT_SECRET_PATH", "telesrv/config"),
		CheckNumberFormat:                 envBoolOr("TELESRV_CHECK_NUMBER_FORMAT", false),
		MTProtoMaxConnections:             envIntOr("TELESRV_MTPROTO_MAX_CONNECTIONS", 200000),
		MTProtoMaxConnectionsPerIP:        envIntOr("TELESRV_MTPROTO_MAX_CONNECTIONS_PER_IP", 4096),
		MTProtoMaxConcurrentHandshakes:    envIntOr("TELESRV_MTPROTO_MAX_CONCURRENT_HANDSHAKES", 256),
		MTProtoRPCMaxInflight:             envIntOr("TELESRV_MTPROTO_RPC_MAX_INFLIGHT", 32),
		MTProtoRPCQueueSize:               envIntOr("TELESRV_MTPROTO_RPC_QUEUE_SIZE", 64),
		MTProtoRPCTimeout:                 envDurationOr("TELESRV_MTPROTO_RPC_TIMEOUT", 30*time.Second),
		MTProtoRPCGlobalWorkers:           envIntOr("TELESRV_MTPROTO_RPC_GLOBAL_WORKERS", 256),
		MTProtoRPCGlobalMaxTasks:          envIntOr("TELESRV_MTPROTO_RPC_GLOBAL_MAX_TASKS", 32768),
		MTProtoRPCGlobalMaxBytes:          envInt64Or("TELESRV_MTPROTO_RPC_GLOBAL_MAX_BYTES", 512<<20),
		MTProtoRPCDeliveryHookWorkers:     envIntOr("TELESRV_MTPROTO_RPC_DELIVERY_HOOK_WORKERS", 32),
		MTProtoRPCDeliveryHookMaxPending:  envIntOr("TELESRV_MTPROTO_RPC_DELIVERY_HOOK_MAX_PENDING", 16_384),
		MTProtoRPCExecutionMaxEntries:     envIntOr("TELESRV_MTPROTO_RPC_EXECUTION_MAX_ENTRIES", 1<<18),
		MTProtoRPCExecutionAuthMaxEntries: envIntOr("TELESRV_MTPROTO_RPC_EXECUTION_AUTH_MAX_ENTRIES", 1<<15),
		MTProtoRPCExecutionSessionMaxEntries: envIntOr(
			"TELESRV_MTPROTO_RPC_EXECUTION_SESSION_MAX_ENTRIES", 1<<14,
		),
		MTProtoRPCExecutionPendingPerAuth:     envIntOr("TELESRV_MTPROTO_RPC_EXECUTION_PENDING_PER_AUTH", 1<<11),
		MTProtoInboundFrameGlobalMaxBytes:     envInt64Or("TELESRV_MTPROTO_INBOUND_FRAME_GLOBAL_MAX_BYTES", 512<<20),
		MTProtoOutboundQueueSize:              envIntOr("TELESRV_MTPROTO_OUTBOUND_QUEUE_SIZE", 128),
		MTProtoOutboundControlQueueSize:       envIntOr("TELESRV_MTPROTO_OUTBOUND_CONTROL_QUEUE_SIZE", 32),
		MTProtoOutboundTrackedGlobalMaxBytes:  envInt64Or("TELESRV_MTPROTO_OUTBOUND_TRACKED_GLOBAL_MAX_BYTES", 512<<20),
		MTProtoOutboundWriteGlobalMaxBytes:    envInt64Or("TELESRV_MTPROTO_OUTBOUND_WRITE_GLOBAL_MAX_BYTES", 512<<20),
		DebugAddr:                             envAllowEmptyOr("TELESRV_DEBUG_ADDR", "127.0.0.1:6060"),
		BotAPIAddr:                            envAllowEmptyOr("TELESRV_BOT_API_ADDR", ""),
		BotAPIWebhookAllowPrivateNetworks:     envBoolOr("TELESRV_BOT_API_WEBHOOK_ALLOW_PRIVATE_NETWORKS", false),
		BotAPIPublicURL:                       strings.TrimSpace(envOr("TELESRV_BOT_API_PUBLIC_URL", "")),
		ServerlessEnabled:                     envBoolOr("TELESRV_SERVERLESS_ENABLE", false),
		ServerlessBasePath:                    envOr("TELESRV_SERVERLESS_BASE_PATH", "/serverless"),
		ServerlessPublicBaseURL:               strings.TrimSpace(envAllowEmptyOr("TELESRV_SERVERLESS_PUBLIC_BASE_URL", "")),
		ServerlessToken:                       strings.TrimSpace(envAllowEmptyOr("TELESRV_SERVERLESS_TOKEN", "")),
		ServerlessBotID:                       envInt64Or("TELESRV_SERVERLESS_BOT_ID", 0),
		ServerlessEngine:                      envOr("TELESRV_SERVERLESS_ENGINE", "stub"),
		ServerlessNodePath:                    strings.TrimSpace(envAllowEmptyOr("TELESRV_SERVERLESS_NODE_PATH", "")),
		ServerlessRuntimeRoot:                 strings.TrimSpace(envAllowEmptyOr("TELESRV_SERVERLESS_RUNTIME_ROOT", "")),
		ServerlessDataDir:                     envOr("TELESRV_SERVERLESS_DATA_DIR", "data/serverless"),
		ServerlessSiteBasePath:                envOr("TELESRV_SERVERLESS_SITE_BASE_PATH", "/app"),
		ServerlessStore:                       envOr("TELESRV_SERVERLESS_STORE", "memory"),
		GramsrvBotChatIDs:                     gramsrvBotChatIDs,
		StarGiftCrossCraftUserIDs:             crossCraftUserIDs,
		AdminAPIAddr:                          envAllowEmptyOr("TELESRV_ADMIN_API_ADDR", ""),
		AdminAPIToken:                         envOr("TELESRV_ADMIN_API_TOKEN", ""),
		PublicBaseURL:                         publicBaseURL,
		StatsTokenSecret:                      envAllowEmptyOr("TELESRV_STATS_TOKEN_SECRET", ""),
		ContactTokenSecret:                    envAllowEmptyOr("TELESRV_CONTACT_TOKEN_SECRET", ""),
		Branding:                              brandConfig,
		UpdatePublicURL:                       updatePublicURL,
		UpdateServiceURL:                      updateServiceURL,
		UpdateRequestTimeout:                  envDurationOr("TELESRV_UPDATE_REQUEST_TIMEOUT", 2*time.Second),
		PublicAppScheme:                       publicAppScheme,
		PublicAppLinkBase:                     publicAppLinkBase,
		PublicWebBaseURL:                      publicWebBaseURL,
		PublicAppName:                         publicAppName,
		PublicWebLanguage:                     envOr("TELESRV_PUBLIC_WEB_LANGUAGE", "en"),
		PublicLinkWebAddr:                     envAllowEmptyOr("TELESRV_PUBLIC_LINK_WEB_ADDR", ""),
		CustomDir:                             envAllowEmptyOr("TELESRV_CUSTOM", ""),
		CustomFragmentEnabled:                 envBoolOr("TELESRV_CUSTOM_FRAGMENT_ENABLE", false),
		CustomFragmentPublicBaseURL:           customFragmentPublicBaseURL,
		CustomFragmentSigningKeyFile:          envAllowEmptyOr("TELESRV_CUSTOM_FRAGMENT_SIGNING_KEY_FILE", ""),
		CustomFragmentGiftCollection:          envAllowEmptyOr("TELESRV_CUSTOM_FRAGMENT_GIFT_COLLECTION", ""),
		CustomFragmentCollectionName:          envOr("TELESRV_CUSTOM_FRAGMENT_COLLECTION_NAME", "InvGram Gifts"),
		CustomFragmentMintAmountNanoton:       envInt64Or("TELESRV_CUSTOM_FRAGMENT_MINT_AMOUNT_NANOTON", 80_000_000),
		CustomFragmentSubwalletID:             envIntOr("TELESRV_CUSTOM_FRAGMENT_SUBWALLET_ID", 0x4752414d),
		CustomFragmentAuthorizationTTL:        envDurationOr("TELESRV_CUSTOM_FRAGMENT_AUTHORIZATION_TTL", 5*time.Minute),
		CustomFragmentLiteserverConfigURL:     envOr("TELESRV_CUSTOM_FRAGMENT_LITESERVER_CONFIG_URL", "https://ton-blockchain.github.io/global.config.json"),
		CustomFragmentABI:                     customFragmentABI,
		StarGiftClaimEnabled:                  envBoolOr("TELESRV_STAR_GIFT_CLAIM_ENABLE", false),
		StarGiftClaimPublicBaseURL:            starGiftClaimPublicBaseURL,
		StarGiftClaimBotToken:                 envAllowEmptyOr("TELESRV_STAR_GIFT_CLAIM_BOT_TOKEN", ""),
		StarGiftClaimTestEnabled:              envBoolOr("TELESRV_STAR_GIFT_CLAIM_TEST_ENABLE", false),
		StarGiftClaimTestPublicBaseURL:        envAllowEmptyOr("TELESRV_STAR_GIFT_CLAIM_TEST_PUBLIC_BASE_URL", ""),
		StarGiftClaimTestBotToken:             envAllowEmptyOr("TELESRV_STAR_GIFT_CLAIM_TEST_BOT_TOKEN", ""),
		StarGiftClaimChallengeTTL:             envDurationOr("TELESRV_STAR_GIFT_CLAIM_CHALLENGE_TTL", 5*time.Minute),
		StarGiftClaimProofTTL:                 envDurationOr("TELESRV_STAR_GIFT_CLAIM_PROOF_TTL", 5*time.Minute),
		StarGiftClaimInitDataTTL:              envDurationOr("TELESRV_STAR_GIFT_CLAIM_INIT_DATA_TTL", 15*time.Minute),
		TelegramLoginEnabled:                  envBoolOr("TELESRV_TELEGRAM_LOGIN_ENABLE", false),
		TelegramLoginIssuer:                   strings.TrimSuffix(envOr("TELESRV_TELEGRAM_LOGIN_ISSUER", publicBaseURL), "/"),
		TelegramLoginAllowHTTP:                envBoolOr("TELESRV_TELEGRAM_LOGIN_ALLOW_HTTP", false),
		TelegramLoginSigningKeysFile:          envOr("TELESRV_TELEGRAM_LOGIN_SIGNING_KEYS_FILE", "data/telegram-login/signing-keys.json"),
		TelegramLoginCodeKeysFile:             envOr("TELESRV_TELEGRAM_LOGIN_CODE_KEYS_FILE", "data/telegram-login/code-keys.json"),
		TelegramLoginSecretPepperFile:         envOr("TELESRV_TELEGRAM_LOGIN_SECRET_PEPPER_FILE", "data/telegram-login/client-secret-pepper"),
		TelegramLoginRequestTTL:               envDurationOr("TELESRV_TELEGRAM_LOGIN_REQUEST_TTL", 5*time.Minute),
		TelegramLoginCodeTTL:                  envDurationOr("TELESRV_TELEGRAM_LOGIN_CODE_TTL", 2*time.Minute),
		TelegramLoginIDTokenTTL:               envDurationOr("TELESRV_TELEGRAM_LOGIN_ID_TOKEN_TTL", time.Hour),
		TelegramLoginTrustedProxyCIDRs:        envListOr("TELESRV_TELEGRAM_LOGIN_TRUSTED_PROXY_CIDRS", nil),
		TrustedProxyCIDRs:                     envListOr("TELESRV_TRUSTED_PROXY_CIDRS", nil),
		TelegramLoginRetention:                envDurationOr("TELESRV_TELEGRAM_LOGIN_RETENTION", 7*24*time.Hour),
		TelegramLoginSweepInterval:            envDurationOr("TELESRV_TELEGRAM_LOGIN_SWEEP_INTERVAL", 5*time.Minute),
		TelegramLoginSweepBatch:               envIntOr("TELESRV_TELEGRAM_LOGIN_SWEEP_BATCH", 500),
		WalletInternalTransfers:               envBoolOr("TELESRV_WALLET_INTERNAL_TRANSFERS", false),
		WalletStateDir:                        strings.TrimSpace(envAllowEmptyOr("TELESRV_WALLET_STATE_DIR", "")),
		WalletKeyFile:                         envOr("TELESRV_WALLET_KEY_FILE", "data/wallet/keys.key"),
		WalletToncenterAPIKey:                 strings.TrimSpace(envAllowEmptyOr("TELESRV_WALLET_TONCENTER_API_KEY", "")),
		OnrampProviders:                       onrampProviders,
		TONEnabled:                            tonEnabled,
		TON:                                   tonConfig,
		TONOffline:                            tonEnabled && envBoolOr("TELESRV_TON_OFFLINE", false),
		TONAuctionOwnerUserID:                 tonAuctionOwnerUserID,
		AdminUIPermissions:                    envListOr("TELESRV_ADMIN_UI_PERMISSIONS", []string{adminPermissionAll}),
		AdminScopedTokens:                     adminScopedTokens,
		GeoIPEndpoints:                        envListOr("TELESRV_GEOIP_ENDPOINTS", nil),
		GeoIPTimeout:                          envDurationOr("TELESRV_GEOIP_TIMEOUT", 2*time.Second),
		GeoIPConcurrency:                      envIntOr("TELESRV_GEOIP_CONCURRENCY", 4),
		GeoIPCacheTTL:                         envDurationOr("TELESRV_GEOIP_CACHE_TTL", 24*time.Hour),
		GeoIPNegativeTTL:                      envDurationOr("TELESRV_GEOIP_NEGATIVE_TTL", 5*time.Minute),
		GeoIPCacheSize:                        envIntOr("TELESRV_GEOIP_CACHE_SIZE", 4096),
		GeoIPRateLimitThreshold:               envIntOr("TELESRV_GEOIP_RATE_LIMIT_THRESHOLD", 3),
		GeoIPRateLimitCooldown:                envDurationOr("TELESRV_GEOIP_RATE_LIMIT_COOLDOWN", 2*time.Minute),
		GeoIPDownThreshold:                    envIntOr("TELESRV_GEOIP_DOWN_THRESHOLD", 2),
		GeoIPDownCooldown:                     envDurationOr("TELESRV_GEOIP_DOWN_COOLDOWN", 30*time.Second),
		AdminUIAddr:                           envOr("TELESRV_ADMIN_UI_ADDR", "127.0.0.1:2600"),
		AdminUIPassword:                       envOr("TELESRV_ADMIN_UI_PASSWORD", ""),
		AdminUIToken:                          envOr("TELESRV_ADMIN_UI_TOKEN", ""),
		AdminSessionKey:                       envOr("TELESRV_ADMIN_SESSION_KEY", ""),
		MTProtoOutboundCriticalGlobalMaxBytes: envInt64Or("TELESRV_MTPROTO_OUTBOUND_CRITICAL_GLOBAL_MAX_BYTES", 64<<20),
		AllowDevPayments:                      envBoolOr("TELESRV_ALLOW_DEV_PAYMENTS", false),
		PaymentProviderOrder:                  envListOr("TELESRV_PAYMENT_PROVIDER_ORDER", []string{"cryptobot", "heleket", "platega", "stripe"}),
		PaymentUSDToRUB:                       fileEnv.envFloatOr("TELESRV_PAYMENT_USD_RUB_RATE", 0),
		PaymentUSDToEUR:                       fileEnv.envFloatOr("TELESRV_PAYMENT_USD_EUR_RATE", 0),
		PaymentUSDToCNY:                       fileEnv.envFloatOr("TELESRV_PAYMENT_USD_CNY_RATE", 0),
		StarsTopupTiers:                       starsTopupTiers,
		PaymentIntentTTL:                      envDurationOr("TELESRV_PAYMENT_INTENT_TTL", 15*time.Minute),
		PaymentReconcileInterval:              envDurationOr("TELESRV_PAYMENT_RECONCILE_INTERVAL", time.Minute),
		PaymentReconcileAttempts:              envIntOr("TELESRV_PAYMENT_RECONCILE_ATTEMPTS", 5),
		PaymentIntentRetention:                envDurationOr("TELESRV_PAYMENT_INTENT_RETENTION", 90*24*time.Hour),
		PaymentProviderConfigs:                paymentProviderConfigs,

		// Use 127.0.0.1 rather than localhost: on Windows localhost resolves to IPv6 ::1 first, while Docker
		// Desktop's port forwarding listens only on IPv4, so an IPv6 connection waits ~1s for the timeout before
		// falling back to IPv4 (measured: localhost connection 1.0s vs 127.0.0.1 6ms). Under a cold-connection
		// burst, each new pool-growing connection waits 1s -> pre-handler thundering herd and stalling.
		// Production overrides this via TELESRV_POSTGRES_DSN; local dev assembles the DSN from password variables.
		PostgresDSN:      postgresDSN(fileEnv),
		PostgresMaxConns: envIntOr("TELESRV_POSTGRES_MAX_CONNS", 50),
		PostgresMinConns: envIntOr("TELESRV_POSTGRES_MIN_CONNS", 16),
		RedisAddr:        envOr("TELESRV_REDIS_ADDR", "127.0.0.1:6399"), // likewise avoid the localhost->IPv6 fallback delay
		RedisPassword:    envAllowEmptyOr("TELESRV_REDIS_PASSWORD", ""),
		RedisDB:          envIntOr("TELESRV_REDIS_DB", 0),

		DevAuthCode:                       envOr("TELESRV_DEV_AUTH_CODE", "12345"),
		AllowInsecureDevelopmentAuth:      envBoolOr("TELESRV_ALLOW_INSECURE_DEVELOPMENT_AUTH", false),
		AuthCodeTTL:                       envDurationOr("TELESRV_AUTH_CODE_TTL", 5*time.Minute),
		PhoneCodeLength:                   envIntOr("TELESRV_PHONE_CODE_LENGTH", 5),
		AuthCodeMaxAttempts:               envIntOr("TELESRV_AUTH_CODE_MAX_ATTEMPTS", 5),
		AuthCodePhoneRateLimit:            envIntOr("TELESRV_AUTH_CODE_PHONE_RATE_LIMIT", 5),
		AuthCodeAuthKeyRateLimit:          envIntOr("TELESRV_AUTH_CODE_AUTH_KEY_RATE_LIMIT", 20),
		AuthCodeRateWindow:                envDurationOr("TELESRV_AUTH_CODE_RATE_WINDOW", 10*time.Minute),
		LoginEmailEnable:                  envBoolOr("TELESRV_LOGIN_EMAIL_ENABLE", false),
		LoginEmailRequireSetup:            envBoolOr("TELESRV_LOGIN_EMAIL_REQUIRE_SETUP", false),
		LoginEmailCodeLength:              envIntOr("TELESRV_LOGIN_EMAIL_CODE_LENGTH", 6),
		WelcomeMessagePhoneTemplate:       envOr("TELESRV_WELCOME_MESSAGE_PHONE_TEMPLATE", domain.DefaultWelcomeMessagePhoneTemplate),
		WelcomeMessageEmailTemplate:       envOr("TELESRV_WELCOME_MESSAGE_EMAIL_TEMPLATE", domain.DefaultWelcomeMessageEmailTemplate),
		LoginCodeMessageTemplate:          envOr("TELESRV_LOGIN_CODE_MESSAGE_TEMPLATE", domain.DefaultLoginCodeMessageTemplate),
		PhoneCodeDeliveryProvider:         strings.ToLower(strings.TrimSpace(envOr("TELESRV_PHONE_CODE_DELIVERY_PROVIDER", "development"))),
		NewsFeed:                          newsFeed,
		SIMBind:                           envBoolOr("TELESRV_SIM_BIND_ENABLE", false),
		SIMBindProjectPrimary:             envBoolOr("TELESRV_SIM_BIND_PROJECT_PRIMARY", false),
		EmailCodeDeliveryProvider:         strings.ToLower(strings.TrimSpace(envOr("TELESRV_EMAIL_CODE_DELIVERY_PROVIDER", "smtp"))),
		OTPWebhookURL:                     envOr("TELESRV_OTP_WEBHOOK_URL", ""),
		OTPWebhookSecret:                  envOr("TELESRV_OTP_WEBHOOK_SECRET", ""),
		OTPWebhookTimeout:                 envDurationOr("TELESRV_OTP_WEBHOOK_TIMEOUT", 5*time.Second),
		ASRURL:                            strings.TrimSpace(envOr("TELESRV_ASR_URL", "")),
		ASRTimeout:                        envDurationOr("TELESRV_ASR_TIMEOUT", 120*time.Second),
		SMTPHost:                          envOr("TELESRV_SMTP_HOST", ""),
		SMTPPort:                          envIntOr("TELESRV_SMTP_PORT", 587),
		SMTPUsername:                      envOr("TELESRV_SMTP_USERNAME", ""),
		SMTPPassword:                      envOr("TELESRV_SMTP_PASSWORD", ""),
		SMTPFrom:                          envOr("TELESRV_SMTP_FROM", ""),
		SMTPFromName:                      envOr("TELESRV_SMTP_FROM_NAME", brandConfig.ProductName),
		SMTPTLSMode:                       strings.ToLower(strings.TrimSpace(envOr("TELESRV_SMTP_TLS", "starttls"))),
		SMTPTimeout:                       envDurationOr("TELESRV_SMTP_TIMEOUT", 10*time.Second),
		LangPackSeedDir:                   envOr("TELESRV_LANGPACK_SEED_DIR", "data/langpack"),
		OfficialGiftsDir:                  envOr("TELESRV_OFFICIAL_GIFTS_DIR", "data/official-gifts"),
		StarGiftTONStartingGrant:          envInt64Or("TELESRV_STARGIFT_TON_STARTING_GRANT", 10_000_000_000),
		BlobBackendKind:                   strings.ToLower(strings.TrimSpace(envOr("TELESRV_BLOB_BACKEND", "localfs"))),
		BlobDir:                           envOr("TELESRV_BLOB_DIR", "data/blobs"),
		BlobStagingDir:                    envOr("TELESRV_BLOB_STAGING_DIR", "data/blob-staging"),
		FrozenAccountPolicy:               strings.ToLower(strings.TrimSpace(envOr("TELESRV_FROZEN_ACCOUNT_POLICY", "ban"))),
		StorageOpaqueUploadPolicy:         strings.ToLower(strings.TrimSpace(envOr("TELESRV_STORAGE_OPAQUE_UPLOAD_POLICY", "log"))),
		StorageEncryptedContainerPolicy:   strings.ToLower(strings.TrimSpace(envOr("TELESRV_STORAGE_ENCRYPTED_CONTAINER_POLICY", "log"))),
		ChatTextPolicy:                    strings.ToLower(strings.TrimSpace(envOr("TELESRV_CHAT_TEXT_POLICY", "block"))),
		ContentPolicyAutoReport:           envBoolOr("TELESRV_CONTENT_POLICY_AUTO_REPORT", true),
		S3Endpoint:                        strings.TrimSpace(envOr("TELESRV_S3_ENDPOINT", "")),
		S3Region:                          strings.TrimSpace(envOr("TELESRV_S3_REGION", "us-east-1")),
		S3Bucket:                          strings.TrimSpace(envOr("TELESRV_S3_BUCKET", "")),
		S3AccessKeyID:                     envOr("TELESRV_S3_ACCESS_KEY_ID", ""),
		S3SecretAccessKey:                 envOr("TELESRV_S3_SECRET_ACCESS_KEY", ""),
		S3UseSSL:                          envBoolOr("TELESRV_S3_USE_SSL", true),
		S3PathStyle:                       envBoolOr("TELESRV_S3_PATH_STYLE", false),
		S3CreateBucket:                    envBoolOr("TELESRV_S3_CREATE_BUCKET", false),
		StorageLowSpaceGuardEnable:        envBoolOr("TELESRV_STORAGE_LOW_SPACE_GUARD_ENABLE", true),
		StorageMinFreeBytes:               envInt64Or("TELESRV_STORAGE_MIN_FREE_BYTES", 1<<30),
		StorageMaxTotalBytes:              envInt64Or("TELESRV_STORAGE_MAX_TOTAL_BYTES", 0),
		StorageUsageRefreshInterval:       envDurationOr("TELESRV_STORAGE_USAGE_REFRESH_INTERVAL", time.Minute),
		StickerSeedDir:                    envOr("TELESRV_STICKER_SEED_DIR", "data/sticker-seed"),
		GifSeedDir:                        envOr("TELESRV_GIF_SEED_DIR", "data/gifs"),
		StickerSeedMaxSets:                envIntOr("TELESRV_STICKER_SEED_MAX_SETS", 300),
		PremiumPromoSeedDir:               envOr("TELESRV_PREMIUM_PROMO_SEED_DIR", "data/premium-promo"),
		IdentityDir:                       envOr("TELESRV_IDENTITY_DIR", "data/identity"),
		MapboxToken:                       envOr("TELESRV_MAPBOX_TOKEN", ""),
		MapTileCacheDir:                   envOr("TELESRV_MAPTILE_CACHE_DIR", "data/maptiles"),
		ExternalMediaEnable:               envBoolOr("TELESRV_EXTERNAL_MEDIA_ENABLE", true),
		ExternalMediaMaxBytes:             int64(envIntOr("TELESRV_EXTERNAL_MEDIA_MAX_BYTES", 10<<20)),
		ExternalMediaRatePerMin:           envIntOr("TELESRV_EXTERNAL_MEDIA_RATE_PER_MIN", 60),
		WebPagePreviewEnable:              envBoolOr("TELESRV_WEBPAGE_PREVIEW_ENABLE", true),
		WebPagePreviewMaxBytes:            int64(envIntOr("TELESRV_WEBPAGE_PREVIEW_MAX_BYTES", 5<<20)),
		WebPagePreviewRatePerMin:          envIntOr("TELESRV_WEBPAGE_PREVIEW_RATE_PER_MIN", 300),
		BusinessAIProvider:                envOr("TELESRV_BUSINESS_AI_PROVIDER", "echo"),
		AIEnabled:                         envBoolOr("TELESRV_AI_ENABLED", true),
		AIProviders:                       loadAIProviders(fileEnv),
		AITimeout:                         envDurationOr("TELESRV_AI_TIMEOUT", 15*time.Second),
		AIRateLimit:                       envIntOr("TELESRV_AI_RATE_LIMIT", 20),
		AIRateWindow:                      envDurationOr("TELESRV_AI_RATE_WINDOW", time.Minute),
		AIPrivacyLogContent:               envBoolOr("TELESRV_AI_LOG_CONTENT", false),
		TranslationEnabled:                envBoolOr("TELESRV_TRANSLATION_ENABLED", true),
		TranslationProviders:              envListOr("TELESRV_TRANSLATION_PROVIDERS", []string{}),
		TranslationTimeout:                envDurationOr("TELESRV_TRANSLATION_TIMEOUT", 15*time.Second),
		TranslationRateLimit:              envIntOr("TELESRV_TRANSLATION_RATE_LIMIT", 60),
		TranslationRateWindow:             envDurationOr("TELESRV_TRANSLATION_RATE_WINDOW", time.Minute),
		TempKeyResolveCacheMaxEntries:     envIntOr("TELESRV_TEMP_KEY_CACHE_MAX_ENTRIES", 262144),
		TempKeyResolveCacheTTL:            envDurationOr("TELESRV_TEMP_KEY_CACHE_TTL", 30*time.Minute),
		ReadModelVersionCacheMaxEntries:   envIntOr("TELESRV_READ_MODEL_VERSION_CACHE_MAX", 1000000),
		ReadModelVersionBatchMaxKeys:      envIntOr("TELESRV_READ_MODEL_VERSION_BATCH_MAX_KEYS", 4096),
		ReadModelVersionBatchWait:         envDurationOr("TELESRV_READ_MODEL_VERSION_BATCH_WAIT", 250*time.Microsecond),
		ReadModelVersionBatchQueue:        envIntOr("TELESRV_READ_MODEL_VERSION_BATCH_QUEUE", 16_384),
		ReadModelVersionBatchTimeout:      envDurationOr("TELESRV_READ_MODEL_VERSION_BATCH_TIMEOUT", 5*time.Second),
		AuthKeyGetBatchMax:                envIntOr("TELESRV_AUTH_KEY_GET_BATCH_MAX", 256),
		AuthKeyGetBatchWait:               envDurationOr("TELESRV_AUTH_KEY_GET_BATCH_WAIT", 250*time.Microsecond),
		AuthKeyGetBatchQueue:              envIntOr("TELESRV_AUTH_KEY_GET_BATCH_QUEUE", 16_384),
		AuthKeyGetBatchTimeout:            envDurationOr("TELESRV_AUTH_KEY_GET_BATCH_TIMEOUT", 5*time.Second),
		ContactReverseBatchMaxPairs:       envIntOr("TELESRV_CONTACT_REVERSE_BATCH_MAX_PAIRS", 4096),
		ContactReverseBatchWait:           envDurationOr("TELESRV_CONTACT_REVERSE_BATCH_WAIT", 2*time.Millisecond),
		ContactReverseBatchQueue:          envIntOr("TELESRV_CONTACT_REVERSE_BATCH_QUEUE", 16_384),
		ContactReverseBatchTimeout:        envDurationOr("TELESRV_CONTACT_REVERSE_BATCH_TIMEOUT", 5*time.Second),
		ContactSnapshotCacheMaxViewers:    envIntOr("TELESRV_CONTACT_SNAPSHOT_CACHE_MAX_VIEWERS", 16_384),
		ProfilePhotoCacheMaxEntries:       envIntOr("TELESRV_PROFILE_PHOTO_CACHE_MAX", 200_000),
		ProfilePhotoCacheTTL:              envDurationOr("TELESRV_PROFILE_PHOTO_CACHE_TTL", 24*time.Hour),
		PeerIdentityCacheMaxEntries:       envIntOr("TELESRV_PEER_IDENTITY_CACHE_MAX", 1000000),
		DialogPrivatePeerCacheMaxEntries:  envIntOr("TELESRV_DIALOG_PRIVATE_PEER_CACHE_MAX", 500000),
		DialogPrivatePeerCacheMaxBytes:    int64(envIntOr("TELESRV_DIALOG_PRIVATE_PEER_CACHE_BYTES_MAX", 256<<20)),
		DialogDraftCacheMaxEntries:        envIntOr("TELESRV_DIALOG_DRAFT_CACHE_MAX", 1000000),
		DialogDraftCacheMaxBytes:          int64(envIntOr("TELESRV_DIALOG_DRAFT_CACHE_BYTES_MAX", 256<<20)),
		UserProjectionFactCacheMaxEntries: envIntOr("TELESRV_USER_PROJECTION_FACT_CACHE_MAX", 1000000),
		StoryActivePeerCacheMaxEntries:    envIntOr("TELESRV_STORY_ACTIVE_PEER_CACHE_MAX", 1000000),
		StoryHiddenListCacheMaxEntries:    envIntOr("TELESRV_STORY_HIDDEN_LIST_CACHE_MAX", 100000),
		StoryHiddenListCacheMaxBytes:      int64(envIntOr("TELESRV_STORY_HIDDEN_LIST_CACHE_BYTES_MAX", 64<<20)),
		DialogListSnapshotCacheMaxEntries: envIntOr("TELESRV_DIALOG_LIST_SNAPSHOT_CACHE_MAX", 10000),
		DialogListSnapshotCacheMaxHeaders: int64(envIntOr("TELESRV_DIALOG_LIST_SNAPSHOT_HEADERS_MAX", 1000000)),
		DialogListSnapshotCacheTTL:        envDurationOr("TELESRV_DIALOG_LIST_SNAPSHOT_CACHE_TTL", 5*time.Minute),
		DialogListSnapshotRedisTTL:        envDurationOr("TELESRV_DIALOG_LIST_SNAPSHOT_REDIS_TTL", time.Hour),
		ActiveChannelIDsCacheMaxEntries:   envIntOr("TELESRV_ACTIVE_CHANNEL_IDS_CACHE_MAX", 32_768),
		ActiveChannelIDsCacheTTL:          envDurationOr("TELESRV_ACTIVE_CHANNEL_IDS_CACHE_TTL", 24*time.Hour),
		ActiveChannelIDsRedisTTL:          envDurationOr("TELESRV_ACTIVE_CHANNEL_IDS_REDIS_TTL", 24*time.Hour),
		ActiveChannelIDsBatchMax:          envIntOr("TELESRV_ACTIVE_CHANNEL_IDS_BATCH_MAX", 128),
		ActiveChannelIDsBatchWait:         envDurationOr("TELESRV_ACTIVE_CHANNEL_IDS_BATCH_WAIT", 100*time.Millisecond),
		ActiveChannelIDsBatchQueue:        envIntOr("TELESRV_ACTIVE_CHANNEL_IDS_BATCH_QUEUE", 16_384),
		ActiveChannelIDsBatchTimeout:      envDurationOr("TELESRV_ACTIVE_CHANNEL_IDS_BATCH_TIMEOUT", 5*time.Second),
		LayerAdvanceBatchMax:              envIntOr("TELESRV_LAYER_ADVANCE_BATCH_MAX", 256),
		LayerAdvanceBatchWait:             envDurationOr("TELESRV_LAYER_ADVANCE_BATCH_WAIT", 250*time.Microsecond),
		LayerAdvanceBatchQueue:            envIntOr("TELESRV_LAYER_ADVANCE_BATCH_QUEUE", 8192),
		LayerAdvanceBatchTimeout:          envDurationOr("TELESRV_LAYER_ADVANCE_BATCH_TIMEOUT", 5*time.Second),
		BootstrapReadyBatchMax:            envIntOr("TELESRV_BOOTSTRAP_READY_BATCH_MAX", 32),
		BootstrapReadyBatchWait:           envDurationOr("TELESRV_BOOTSTRAP_READY_BATCH_WAIT", 100*time.Millisecond),
		BootstrapReadyBatchQueue:          envIntOr("TELESRV_BOOTSTRAP_READY_BATCH_QUEUE", 16_384),
		BootstrapReadyBatchTimeout:        envDurationOr("TELESRV_BOOTSTRAP_READY_BATCH_TIMEOUT", 5*time.Second),
		PresenceLastSeenBatchMax:          envIntOr("TELESRV_PRESENCE_LAST_SEEN_BATCH_MAX", 512),
		PresenceLastSeenBatchWait:         envDurationOr("TELESRV_PRESENCE_LAST_SEEN_BATCH_WAIT", time.Second),
		PresenceLastSeenBatchQueue:        envIntOr("TELESRV_PRESENCE_LAST_SEEN_BATCH_QUEUE", 65_536),
		PresenceLastSeenBatchTimeout:      envDurationOr("TELESRV_PRESENCE_LAST_SEEN_BATCH_TIMEOUT", 5*time.Second),
		PresenceLastSeenDrainTimeout:      envDurationOr("TELESRV_PRESENCE_LAST_SEEN_DRAIN_TIMEOUT", 10*time.Second),
		ChannelRowCacheMaxEntries:         envIntOr("TELESRV_CHANNEL_ROW_CACHE_MAX", 50000),
		ChannelTopMessageCacheMaxEntries:  envIntOr("TELESRV_CHANNEL_TOP_MESSAGE_CACHE_MAX", 100000),
		ChannelMemberCacheMaxEntries:      envIntOr("TELESRV_CHANNEL_MEMBER_CACHE_MAX", 1000000),
		ChannelDialogCacheMaxEntries:      envIntOr("TELESRV_CHANNEL_DIALOG_CACHE_MAX", 1000000),
		ChannelDifferenceCacheMaxEntries:  envIntOr("TELESRV_CHANNEL_DIFFERENCE_CACHE_MAX", 8192),
		ChannelDifferenceCacheMaxBytes:    int64(envIntOr("TELESRV_CHANNEL_DIFFERENCE_CACHE_BYTES_MAX", 256<<20)),
		ChannelDifferenceCacheTTL:         envDurationOr("TELESRV_CHANNEL_DIFFERENCE_CACHE_TTL", 5*time.Minute),
		ChannelBoostCacheMaxEntries:       envIntOr("TELESRV_CHANNEL_BOOST_CACHE_MAX", 100000),
		ChannelBoostCacheTTL:              envDurationOr("TELESRV_CHANNEL_BOOST_CACHE_TTL", 10*time.Second),

		OutboxWorkers:         envIntOr("TELESRV_OUTBOX_WORKERS", 4),
		OutboxBatch:           envIntOr("TELESRV_OUTBOX_BATCH", 10),
		OutboxInterval:        envDurationOr("TELESRV_OUTBOX_INTERVAL", 200*time.Millisecond),
		OutboxLeaseTimeout:    envDurationOr("TELESRV_OUTBOX_LEASE_TIMEOUT", 30*time.Second),
		OutboxPoisonRetention: envDurationOr("TELESRV_OUTBOX_POISON_RETENTION", time.Minute),
		OutboxPoisonCleanupInterval: envDurationOr(
			"TELESRV_OUTBOX_POISON_CLEANUP_INTERVAL", 15*time.Second,
		),
		OutboundPushTimeout:        envDurationOr("TELESRV_OUTBOUND_PUSH_TIMEOUT", 200*time.Millisecond),
		PushEnabled:                envBoolOr("TELESRV_PUSH_ENABLED", false),
		PushAlways:                 envBoolOr("TELESRV_PUSH_ALWAYS", false),
		PushHideText:               envBoolOr("TELESRV_PUSH_HIDE_TEXT", false),
		PushFCMServiceAccountFile:  envOr("TELESRV_PUSH_FCM_SERVICE_ACCOUNT_FILE", ""),
		PushFCMProjectID:           envOr("TELESRV_PUSH_FCM_PROJECT_ID", ""),
		PushFCMTokenURL:            envOr("TELESRV_PUSH_FCM_TOKEN_URL", ""),
		PushFCMScope:               envOr("TELESRV_PUSH_FCM_SCOPE", ""),
		PushDebounce:               envDurationOr("TELESRV_PUSH_DEBOUNCE", 30*time.Second),
		PushSendTimeout:            envDurationOr("TELESRV_PUSH_SEND_TIMEOUT", 5*time.Second),
		PushWebPushVAPIDPrivateKey: envOr("TELESRV_PUSH_WEBPUSH_VAPID_PRIVATE_KEY", ""),
		PushWebPushVAPIDPublicKey:  envOr("TELESRV_PUSH_WEBPUSH_VAPID_PUBLIC_KEY", ""),
		PushWebPushSubject:         envOr("TELESRV_PUSH_WEBPUSH_SUBJECT", ""),
		PushWebPushTTL:             envIntOr("TELESRV_PUSH_WEBPUSH_TTL", 86400),
		PushBarkServer:             envOr("TELESRV_PUSH_BARK_SERVER", ""),
		PushBarkSound:              envOr("TELESRV_PUSH_BARK_SOUND", ""),
		PushBarkGroup:              envOr("TELESRV_PUSH_BARK_GROUP", ""),
		PushNtfyServer:             envOr("TELESRV_PUSH_NTFY_SERVER", ""),
		PushNtfyToken:              envOr("TELESRV_PUSH_NTFY_TOKEN", ""),
		PushAPNsKeyFile:            envOr("TELESRV_PUSH_APNS_KEY_FILE", ""),
		PushAPNsKeyID:              envOr("TELESRV_PUSH_APNS_KEY_ID", ""),
		PushAPNsTeamID:             envOr("TELESRV_PUSH_APNS_TEAM_ID", ""),
		PushAPNsTopic:              envOr("TELESRV_PUSH_APNS_TOPIC", ""),
		PushAPNsBaseURL:            envOr("TELESRV_PUSH_APNS_BASE_URL", ""),
		SendRateLimit:              envIntOr("TELESRV_SEND_RATE_LIMIT", 30),
		SendRateWindow:             envDurationOr("TELESRV_SEND_RATE_WINDOW", time.Minute),
		CatchupRateLimit:           envIntOr("TELESRV_CATCHUP_RATE_LIMIT", 0),
		CatchupRateWindow:          envDurationOr("TELESRV_CATCHUP_RATE_WINDOW", time.Minute),
		SRPRateLimit:               envIntOr("TELESRV_SRP_RATE_LIMIT", 10),
		SRPRateWindow:              envDurationOr("TELESRV_SRP_RATE_WINDOW", time.Minute),
		WithdrawalRateLimit:        envIntOr("TELESRV_WITHDRAWAL_RATE_LIMIT", 5),
		WithdrawalRateWindow:       envDurationOr("TELESRV_WITHDRAWAL_RATE_WINDOW", time.Minute),
		PaymentRateLimit:           envIntOr("TELESRV_PAYMENT_RATE_LIMIT", 30),
		PaymentRateWindow:          envDurationOr("TELESRV_PAYMENT_RATE_WINDOW", time.Minute),
		ClaimAPIRateLimit:          envIntOr("TELESRV_CLAIM_API_RATE_LIMIT", 60),
		ClaimAPIRateWindow:         envDurationOr("TELESRV_CLAIM_API_RATE_WINDOW", time.Minute),
		ClaimWithdrawRateLimit:     envIntOr("TELESRV_CLAIM_WITHDRAW_RATE_LIMIT", 10),
		ClaimWithdrawRateWindow: envDurationOr(
			"TELESRV_CLAIM_WITHDRAW_RATE_WINDOW", time.Minute,
		),
		ChannelNudgeMaxTargets: envIntOr("TELESRV_CHANNEL_NUDGE_MAX_TARGETS", 0),
		UpdateEventRetention:   envDurationOr("TELESRV_UPDATE_EVENT_RETENTION", 168*time.Hour),
		BotAPIUpdateRetention:  envDurationOr("TELESRV_BOT_API_UPDATE_RETENTION", 24*time.Hour),
		OrphanAuthKeyRetention: envDurationOr("TELESRV_ORPHAN_AUTH_KEY_RETENTION", 24*time.Hour),
		RetentionInterval:      envDurationOr("TELESRV_RETENTION_INTERVAL", time.Hour),
		RetentionBatch:         envIntOr("TELESRV_RETENTION_BATCH", 10000),
		StatsRetention:         envDurationOr("TELESRV_STATS_RETENTION", 90*24*time.Hour),
		UploadPartTTL:          envDurationOr("TELESRV_UPLOAD_PART_TTL", 24*time.Hour),
		UploadPartGCInterval:   envDurationOr("TELESRV_UPLOAD_PART_GC_INTERVAL", 30*time.Minute),
		UploadPartGCBatch:      envIntOr("TELESRV_UPLOAD_PART_GC_BATCH", 10000),
		UploadInFlightMaxBytes: envInt64Or("TELESRV_UPLOAD_INFLIGHT_MAX_BYTES", 4194304000),
		UploadInFlightMaxParts: envIntOr("TELESRV_UPLOAD_INFLIGHT_MAX_PARTS", 8000),
		UploadInFlightMaxFiles: envIntOr("TELESRV_UPLOAD_INFLIGHT_MAX_FILES", 64),

		CallRingTimeout:        envDurationOr("TELESRV_CALL_RING_TIMEOUT", 90*time.Second),
		CallTombstoneTTL:       envDurationOr("TELESRV_CALL_TOMBSTONE_TTL", 60*time.Second),
		CallMaxActivePerUser:   envIntOr("TELESRV_CALL_MAX_ACTIVE_PER_USER", 4),
		CallRegistryMaxEntries: envIntOr("TELESRV_CALL_REGISTRY_MAX_ENTRIES", 10_000),
		CallSignalingMaxBytes:  envIntOr("TELESRV_CALL_SIGNALING_MAX_BYTES", 65536),
		CallSignalingRate:      envIntOr("TELESRV_CALL_SIGNALING_RATE", 50),
		CallExpiryInterval:     envDurationOr("TELESRV_CALL_EXPIRY_INTERVAL", time.Second),

		PremiumGrantMonths:               envIntOr("TELESRV_PREMIUM_GRANT_MONTHS", 3),
		AutoSubscribeChannels:            autoSubscribeChannelIDs,
		PremiumBotUsername:               premiumBotUsername,
		PremiumBotUserID:                 premiumBotUserID,
		PremiumPlans:                     premiumPlans,
		PasskeyRPID:                      envOr("TELESRV_PASSKEY_RP_ID", "telesrv.net"),
		PasskeyAllowedOrigins:            envListOr("TELESRV_PASSKEY_ALLOWED_ORIGINS", nil),
		StarsStartingGrant:               int64(envIntOr("TELESRV_STARS_STARTING_GRANT", 1000)),
		StartingGrantPepperFile:          envOr("TELESRV_STARS_STARTING_GRANT_PEPPER_FILE", "data/starting-grant/pepper"),
		StartingGrantMaxPerAddress:       envIntOr("TELESRV_STARS_STARTING_GRANT_MAX_PER_ADDRESS", 3),
		StartingGrantWindow:              envDurationOr("TELESRV_STARS_STARTING_GRANT_WINDOW", 90*24*time.Hour),
		PremiumSweepInterval:             envDurationOr("TELESRV_PREMIUM_SWEEP_INTERVAL", time.Minute),
		PremiumSweepBatch:                envIntOr("TELESRV_PREMIUM_SWEEP_BATCH", 500),
		StarGiftSweepInterval:            envDurationOr("TELESRV_STARGIFT_SWEEP_INTERVAL", 15*time.Second),
		StarGiftSweepBatch:               envIntOr("TELESRV_STARGIFT_SWEEP_BATCH", 1000),
		StarGiftTransferStars:            int64(envIntOr("TELESRV_STARGIFT_TRANSFER_STARS", 25)),
		StarGiftDropOriginalDetailsStars: int64(envIntOr("TELESRV_STARGIFT_DROP_DETAILS_STARS", 25)),
		StarGiftOfferMinStars:            envIntOr("TELESRV_STARGIFT_OFFER_MIN_STARS", 1),
		StarGiftStarsProceedsPermille:    envIntOr("TELESRV_STARGIFT_STARS_PROCEEDS_PERMILLE", 1000),
		StarGiftTONProceedsPermille:      envIntOr("TELESRV_STARGIFT_TON_PROCEEDS_PERMILLE", 1000),
		StarGiftExportDelay:              envDurationOr("TELESRV_STARGIFT_EXPORT_DELAY", 0),
		StarGiftTransferDelay:            envDurationOr("TELESRV_STARGIFT_TRANSFER_DELAY", 0),
		StarGiftResellDelay:              envDurationOr("TELESRV_STARGIFT_RESELL_DELAY", 0),
		StarGiftCraftDelay:               envDurationOr("TELESRV_STARGIFT_CRAFT_DELAY", 0),
		StarGiftCraftChancePermille:      envIntOr("TELESRV_STARGIFT_CRAFT_CHANCE_PERMILLE", 250),
		DonationsEnabled:                 envBoolOr("TELESRV_DONATIONS_ENABLED", false),
		DonationWalletKeyPath:            envOr("TELESRV_DONATION_WALLET_KEY_PATH", "data/donation_wallet.key"),
		DonationWalletKey:                strings.TrimSpace(envAllowEmptyOr("TELESRV_DONATION_WALLET_KEY", "")),
		DonationPollInterval:             envDurationOr("TELESRV_DONATION_POLL_INTERVAL", 5*time.Second),

		RatingEnabled:           envBoolOr("TELESRV_RATING_ENABLED", true),
		RatingPendingDelay:      envDurationOr("TELESRV_RATING_PENDING_DELAY", 24*time.Hour),
		RatingRecomputeInterval: envDurationOr("TELESRV_RATING_RECOMPUTE_INTERVAL", 15*time.Minute),
		RatingRecomputeBatch:    envIntOr("TELESRV_RATING_RECOMPUTE_BATCH", 500),
		RatingStaleAfter:        envDurationOr("TELESRV_RATING_STALE_AFTER", 6*time.Hour),
		// Weight defaults are read from the domain formula itself so the shipped
		// behaviour cannot drift from domain.DefaultAccountRatingWeights().
		RatingWeightStarsReceivedPermille: envInt64Or("TELESRV_RATING_WEIGHT_STARS_RECEIVED_PERMILLE", defaultRatingWeights.StarsReceivedPermille),
		RatingWeightStarsSpentPermille:    envInt64Or("TELESRV_RATING_WEIGHT_STARS_SPENT_PERMILLE", defaultRatingWeights.StarsSpentPermille),
		RatingWeightMessageSent:           envInt64Or("TELESRV_RATING_WEIGHT_MESSAGE_SENT", defaultRatingWeights.PerMessageSent),
		RatingWeightAccountAgeDay:         envInt64Or("TELESRV_RATING_WEIGHT_ACCOUNT_AGE_DAY", defaultRatingWeights.PerAccountAgeDay),
		RatingWeightGiftReceived:          envInt64Or("TELESRV_RATING_WEIGHT_GIFT_RECEIVED", defaultRatingWeights.PerGiftReceived),
		RatingWeightModerationCase:        envInt64Or("TELESRV_RATING_WEIGHT_MODERATION_CASE", defaultRatingWeights.PerModerationCase),
		RatingWeightScamPenalty:           envInt64Or("TELESRV_RATING_WEIGHT_SCAM_PENALTY", defaultRatingWeights.ScamPenalty),
		RatingWeightFakePenalty:           envInt64Or("TELESRV_RATING_WEIGHT_FAKE_PENALTY", defaultRatingWeights.FakePenalty),
		RatingActivityCap:                 envInt64Or("TELESRV_RATING_ACTIVITY_CAP", defaultRatingWeights.ActivityCap),
		CollectibleUsernameURLTemplate:    strings.TrimSpace(envAllowEmptyOr("TELESRV_COLLECTIBLE_USERNAME_URL_TEMPLATE", "")),

		// Official verification defaults ship the feature on with the official bar
		// in place: user accounts are not accepted, a rejection costs a month, and
		// an applicant can neither flood the queue nor keep an unbounded number of
		// applications open.
		VerificationEnabled:          envBoolOr("TELESRV_VERIFICATION_ENABLED", true),
		VerificationAllowUserTargets: envBoolOr("TELESRV_VERIFICATION_ALLOW_USER_TARGETS", false),
		VerificationRejectCooldown:   envDurationOr("TELESRV_VERIFICATION_REJECT_COOLDOWN", 720*time.Hour),
		VerificationApplyRateLimit:   envIntOr("TELESRV_VERIFICATION_APPLY_RATE_LIMIT", 3),
		VerificationApplyRateWindow:  envDurationOr("TELESRV_VERIFICATION_APPLY_RATE_WINDOW", 24*time.Hour),
		VerificationBotRateLimit:     envIntOr("TELESRV_VERIFICATION_BOT_RATE_LIMIT", 30),
		VerificationBotRateWindow:    envDurationOr("TELESRV_VERIFICATION_BOT_RATE_WINDOW", time.Minute),
		VerificationNotifyInterval:   envDurationOr("TELESRV_VERIFICATION_NOTIFY_INTERVAL", 15*time.Second),
		VerificationNotifyBatch:      envIntOr("TELESRV_VERIFICATION_NOTIFY_BATCH", 50),
		// Empty keeps the built-in English defaults: domain trims and falls
		// back when the stored text is blank (domain.SetModerationProfileWarning).
		ScamProfileWarning:           envOr("TELESRV_SCAM_WARNING", ""),
		FakeProfileWarning:           envOr("TELESRV_FAKE_WARNING", ""),
		BroadcastWorkerInterval:      envDurationOr("TELESRV_BROADCAST_WORKER_INTERVAL", 3*time.Second),
		BroadcastWorkerLease:         envDurationOr("TELESRV_BROADCAST_WORKER_LEASE", 30*time.Second),
		BroadcastMaterializeBatch:    envIntOr("TELESRV_BROADCAST_MATERIALIZE_BATCH", 200),
		BroadcastDeliveryBatch:       envIntOr("TELESRV_BROADCAST_DELIVERY_BATCH", 50),
		VerificationMaxActivePerUser: envIntOr("TELESRV_VERIFICATION_MAX_ACTIVE_PER_USER", 3),

		BotVerificationEnabled:        envBoolOr("TELESRV_BOT_VERIFICATION_ENABLED", true),
		BotVerificationMaxPerVerifier: envIntOr("TELESRV_BOT_VERIFICATION_MAX_PER_VERIFIER", domain.MaxCustomVerificationsPerVerifier),
		// The applicant budget is deliberately looser than the official one
		// (TELESRV_VERIFICATION_APPLY_RATE_LIMIT=3): a deployment can run many
		// verifier bots, and filing with a second company is not a retry of the first.
		BotVerificationRequestRateLimit:  envIntOr("TELESRV_BOT_VERIFICATION_REQUEST_RATE_LIMIT", 5),
		BotVerificationRequestRateWindow: envDurationOr("TELESRV_BOT_VERIFICATION_REQUEST_RATE_WINDOW", 24*time.Hour),

		GroupCallCheckTTL:        envDurationOr("TELESRV_GROUPCALL_CHECK_TTL", 45*time.Second),
		GroupCallSweepInterval:   envDurationOr("TELESRV_GROUPCALL_SWEEP_INTERVAL", 10*time.Second),
		GroupCallMaxParticipants: envIntOr("TELESRV_GROUPCALL_MAX_PARTICIPANTS", 32),

		TURNEnable:            envBoolOr("TELESRV_TURN_ENABLE", true),
		TURNUDPPort:           envIntOr("TELESRV_TURN_UDP_PORT", 12400),
		TURNAdvertiseIP:       envOr("TELESRV_TURN_ADVERTISE_IP", ""),
		TURNSecret:            envOr("TELESRV_TURN_SECRET", ""),
		TURNRelayMinPort:      envIntOr("TELESRV_TURN_RELAY_MIN_PORT", 12500),
		TURNRelayMaxPort:      envIntOr("TELESRV_TURN_RELAY_MAX_PORT", 12999),
		CallTURNCredentialTTL: envDurationOr("TELESRV_CALL_TURN_CREDENTIAL_TTL", 6*time.Hour),
		CallForceRelay:        envBoolOr("TELESRV_CALL_FORCE_RELAY", false),

		SFUEnable:      envBoolOr("TELESRV_SFU_ENABLE", true),
		SFUUDPPort:     envIntOr("TELESRV_SFU_UDP_PORT", 12399),
		SFUAdvertiseIP: envOr("TELESRV_SFU_ADVERTISE_IP", ""),

		LiveStreamEnable:      envBoolOr("TELESRV_LIVESTREAM_ENABLE", true),
		LiveStreamRtmpAddr:    envOr("TELESRV_LIVESTREAM_RTMP_ADDR", ":2400"),
		LiveStreamRtmpURL:     envOr("TELESRV_LIVESTREAM_RTMP_URL", ""),
		LiveStreamFFmpegPath:  envOr("TELESRV_LIVESTREAM_FFMPEG_PATH", "ffmpeg"),
		LiveStreamWorkDir:     envOr("TELESRV_LIVESTREAM_WORK_DIR", ""),
		LiveStreamSegmentKeep: envIntOr("TELESRV_LIVESTREAM_SEGMENT_KEEP", 32),
	}
	if err := validateLoginEmailConfig(cfg); err != nil {
		return Config{}, err
	}
	if err := validateRPCExecutionConfig(cfg); err != nil {
		return Config{}, err
	}
	if err := validateASRConfig(cfg); err != nil {
		return Config{}, err
	}
	if cfg.ContactSnapshotCacheMaxViewers <= 0 {
		return Config{}, fmt.Errorf("TELESRV_CONTACT_SNAPSHOT_CACHE_MAX_VIEWERS must be positive")
	}
	if cfg.ProfilePhotoCacheMaxEntries <= 0 {
		return Config{}, fmt.Errorf("TELESRV_PROFILE_PHOTO_CACHE_MAX must be positive")
	}
	if cfg.ProfilePhotoCacheTTL <= 0 || cfg.ProfilePhotoCacheTTL > 7*24*time.Hour {
		return Config{}, fmt.Errorf("TELESRV_PROFILE_PHOTO_CACHE_TTL must be greater than zero and at most 168h")
	}
	if err := validateStarGiftConfig(cfg); err != nil {
		return Config{}, err
	}
	if err := validateWalletConfig(cfg); err != nil {
		return Config{}, err
	}
	if err := validateTONConfig(cfg); err != nil {
		return Config{}, err
	}
	if err := validateAccountRatingConfig(cfg); err != nil {
		return Config{}, err
	}
	if err := validateCollectibleUsernameConfig(cfg); err != nil {
		return Config{}, err
	}
	if err := validateVerificationConfig(cfg); err != nil {
		return Config{}, err
	}
	if err := validateAdminRBACConfig(cfg); err != nil {
		return Config{}, err
	}
	if err := validateTrustedProxyConfig(cfg); err != nil {
		return Config{}, err
	}
	if err := validateTelegramLoginConfig(cfg); err != nil {
		return Config{}, err
	}
	if err := validateServerlessConfig(cfg); err != nil {
		return Config{}, err
	}
	if err := validateCustomFragmentConfig(cfg); err != nil {
		return Config{}, err
	}
	if err := validateStarGiftClaimConfig(cfg); err != nil {
		return Config{}, err
	}
	if err := validateGeoIPConfig(cfg); err != nil {
		return Config{}, err
	}
	if err := validateBlobStorageConfig(cfg); err != nil {
		return Config{}, err
	}
	if cfg.StatsRetention < 62*24*time.Hour || cfg.StatsRetention > 365*24*time.Hour {
		return Config{}, fmt.Errorf("TELESRV_STATS_RETENTION must be 62d..365d")
	}
	switch cfg.FrozenAccountPolicy {
	case "ban", "readonly":
	default:
		return Config{}, fmt.Errorf("TELESRV_FROZEN_ACCOUNT_POLICY must be ban or readonly")
	}
	switch cfg.StorageOpaqueUploadPolicy {
	case "block", "log", "off":
	default:
		return Config{}, fmt.Errorf("TELESRV_STORAGE_OPAQUE_UPLOAD_POLICY must be block, log, or off")
	}
	switch cfg.StorageEncryptedContainerPolicy {
	case "block", "log", "off":
	default:
		return Config{}, fmt.Errorf("TELESRV_STORAGE_ENCRYPTED_CONTAINER_POLICY must be block, log, or off")
	}
	switch cfg.ChatTextPolicy {
	case "block", "log", "off":
	default:
		return Config{}, fmt.Errorf("TELESRV_CHAT_TEXT_POLICY must be block, log, or off")
	}
	if cfg.DC <= 0 || int64(cfg.DC) > int64(1<<31-1) {
		return Config{}, fmt.Errorf("TELESRV_DC must be a positive TL int32")
	}
	if cfg.UpdateRequestTimeout <= 0 || cfg.UpdateRequestTimeout > 30*time.Second {
		return Config{}, fmt.Errorf("TELESRV_UPDATE_REQUEST_TIMEOUT must be greater than zero and at most 30s")
	}
	if cfg.DialogListSnapshotRedisTTL <= 0 {
		return Config{}, fmt.Errorf("TELESRV_DIALOG_LIST_SNAPSHOT_REDIS_TTL must be greater than zero")
	}
	if cfg.ActiveChannelIDsCacheMaxEntries <= 0 || cfg.ActiveChannelIDsCacheMaxEntries > 1_000_000 {
		return Config{}, fmt.Errorf("TELESRV_ACTIVE_CHANNEL_IDS_CACHE_MAX must be in [1,1000000]")
	}
	if cfg.ActiveChannelIDsCacheTTL <= 0 || cfg.ActiveChannelIDsCacheTTL > 7*24*time.Hour {
		return Config{}, fmt.Errorf("TELESRV_ACTIVE_CHANNEL_IDS_CACHE_TTL must be greater than zero and at most 168h")
	}
	if cfg.ActiveChannelIDsRedisTTL <= 0 || cfg.ActiveChannelIDsRedisTTL > 30*24*time.Hour {
		return Config{}, fmt.Errorf("TELESRV_ACTIVE_CHANNEL_IDS_REDIS_TTL must be greater than zero and at most 720h")
	}
	if cfg.ActiveChannelIDsBatchMax <= 0 || cfg.ActiveChannelIDsBatchMax > 4096 {
		return Config{}, fmt.Errorf("TELESRV_ACTIVE_CHANNEL_IDS_BATCH_MAX must be in [1,4096]")
	}
	if cfg.ActiveChannelIDsBatchWait <= 0 || cfg.ActiveChannelIDsBatchWait > time.Second {
		return Config{}, fmt.Errorf("TELESRV_ACTIVE_CHANNEL_IDS_BATCH_WAIT must be greater than zero and at most 1s")
	}
	if cfg.ActiveChannelIDsBatchQueue < cfg.ActiveChannelIDsBatchMax || cfg.ActiveChannelIDsBatchQueue > 1<<20 {
		return Config{}, fmt.Errorf("TELESRV_ACTIVE_CHANNEL_IDS_BATCH_QUEUE must be in [TELESRV_ACTIVE_CHANNEL_IDS_BATCH_MAX,1048576]")
	}
	if cfg.ActiveChannelIDsBatchTimeout <= 0 || cfg.ActiveChannelIDsBatchTimeout > 30*time.Second {
		return Config{}, fmt.Errorf("TELESRV_ACTIVE_CHANNEL_IDS_BATCH_TIMEOUT must be greater than zero and at most 30s")
	}
	if cfg.ReadModelVersionBatchMaxKeys <= 0 || cfg.ReadModelVersionBatchMaxKeys > 1<<16 {
		return Config{}, fmt.Errorf("TELESRV_READ_MODEL_VERSION_BATCH_MAX_KEYS must be in [1,65536]")
	}
	if cfg.ReadModelVersionBatchWait <= 0 || cfg.ReadModelVersionBatchWait > 10*time.Millisecond {
		return Config{}, fmt.Errorf("TELESRV_READ_MODEL_VERSION_BATCH_WAIT must be greater than zero and at most 10ms")
	}
	if cfg.ReadModelVersionBatchQueue <= 0 || cfg.ReadModelVersionBatchQueue > 1<<20 {
		return Config{}, fmt.Errorf("TELESRV_READ_MODEL_VERSION_BATCH_QUEUE must be in [1,1048576]")
	}
	if cfg.ReadModelVersionBatchTimeout <= 0 || cfg.ReadModelVersionBatchTimeout > 30*time.Second {
		return Config{}, fmt.Errorf("TELESRV_READ_MODEL_VERSION_BATCH_TIMEOUT must be greater than zero and at most 30s")
	}
	if cfg.AuthKeyGetBatchMax <= 0 || cfg.AuthKeyGetBatchMax > 4096 {
		return Config{}, fmt.Errorf("TELESRV_AUTH_KEY_GET_BATCH_MAX must be in [1,4096]")
	}
	if cfg.AuthKeyGetBatchWait <= 0 || cfg.AuthKeyGetBatchWait > 10*time.Millisecond {
		return Config{}, fmt.Errorf("TELESRV_AUTH_KEY_GET_BATCH_WAIT must be greater than zero and at most 10ms")
	}
	if cfg.AuthKeyGetBatchQueue < cfg.AuthKeyGetBatchMax || cfg.AuthKeyGetBatchQueue > 1<<20 {
		return Config{}, fmt.Errorf("TELESRV_AUTH_KEY_GET_BATCH_QUEUE must be in [TELESRV_AUTH_KEY_GET_BATCH_MAX,1048576]")
	}
	if cfg.AuthKeyGetBatchTimeout <= 0 || cfg.AuthKeyGetBatchTimeout > 30*time.Second {
		return Config{}, fmt.Errorf("TELESRV_AUTH_KEY_GET_BATCH_TIMEOUT must be greater than zero and at most 30s")
	}
	if cfg.ContactReverseBatchMaxPairs <= 0 || cfg.ContactReverseBatchMaxPairs > 1<<16 {
		return Config{}, fmt.Errorf("TELESRV_CONTACT_REVERSE_BATCH_MAX_PAIRS must be in [1,65536]")
	}
	if cfg.ContactReverseBatchWait <= 0 || cfg.ContactReverseBatchWait > 10*time.Millisecond {
		return Config{}, fmt.Errorf("TELESRV_CONTACT_REVERSE_BATCH_WAIT must be greater than zero and at most 10ms")
	}
	if cfg.ContactReverseBatchQueue <= 0 || cfg.ContactReverseBatchQueue > 1<<20 {
		return Config{}, fmt.Errorf("TELESRV_CONTACT_REVERSE_BATCH_QUEUE must be in [1,1048576]")
	}
	if cfg.ContactReverseBatchTimeout <= 0 || cfg.ContactReverseBatchTimeout > 30*time.Second {
		return Config{}, fmt.Errorf("TELESRV_CONTACT_REVERSE_BATCH_TIMEOUT must be greater than zero and at most 30s")
	}
	if cfg.ChannelDifferenceCacheMaxEntries > 0 {
		if cfg.ChannelDifferenceCacheMaxBytes <= 0 {
			return Config{}, fmt.Errorf("TELESRV_CHANNEL_DIFFERENCE_CACHE_BYTES_MAX must be greater than zero when the cache is enabled")
		}
		if cfg.ChannelDifferenceCacheTTL <= 0 || cfg.ChannelDifferenceCacheTTL > 24*time.Hour {
			return Config{}, fmt.Errorf("TELESRV_CHANNEL_DIFFERENCE_CACHE_TTL must be greater than zero and at most 24h when the cache is enabled")
		}
	}
	if cfg.LayerAdvanceBatchMax <= 0 || cfg.LayerAdvanceBatchMax > 4096 {
		return Config{}, fmt.Errorf("TELESRV_LAYER_ADVANCE_BATCH_MAX must be in [1,4096]")
	}
	if cfg.LayerAdvanceBatchWait <= 0 || cfg.LayerAdvanceBatchWait > 10*time.Millisecond {
		return Config{}, fmt.Errorf("TELESRV_LAYER_ADVANCE_BATCH_WAIT must be greater than zero and at most 10ms")
	}
	if cfg.LayerAdvanceBatchQueue < cfg.LayerAdvanceBatchMax || cfg.LayerAdvanceBatchQueue > 1<<20 {
		return Config{}, fmt.Errorf("TELESRV_LAYER_ADVANCE_BATCH_QUEUE must be in [TELESRV_LAYER_ADVANCE_BATCH_MAX,1048576]")
	}
	if cfg.LayerAdvanceBatchTimeout <= 0 || cfg.LayerAdvanceBatchTimeout > 30*time.Second {
		return Config{}, fmt.Errorf("TELESRV_LAYER_ADVANCE_BATCH_TIMEOUT must be greater than zero and at most 30s")
	}
	if cfg.BootstrapReadyBatchMax <= 0 || cfg.BootstrapReadyBatchMax > 4096 {
		return Config{}, fmt.Errorf("TELESRV_BOOTSTRAP_READY_BATCH_MAX must be in [1,4096]")
	}
	if cfg.BootstrapReadyBatchWait <= 0 || cfg.BootstrapReadyBatchWait > time.Second {
		return Config{}, fmt.Errorf("TELESRV_BOOTSTRAP_READY_BATCH_WAIT must be greater than zero and at most 1s")
	}
	if cfg.BootstrapReadyBatchQueue < cfg.BootstrapReadyBatchMax || cfg.BootstrapReadyBatchQueue > 1<<20 {
		return Config{}, fmt.Errorf("TELESRV_BOOTSTRAP_READY_BATCH_QUEUE must be in [TELESRV_BOOTSTRAP_READY_BATCH_MAX,1048576]")
	}
	if cfg.BootstrapReadyBatchTimeout <= 0 || cfg.BootstrapReadyBatchTimeout > 30*time.Second {
		return Config{}, fmt.Errorf("TELESRV_BOOTSTRAP_READY_BATCH_TIMEOUT must be greater than zero and at most 30s")
	}
	if cfg.PresenceLastSeenBatchMax <= 0 || cfg.PresenceLastSeenBatchMax > 4096 {
		return Config{}, fmt.Errorf("TELESRV_PRESENCE_LAST_SEEN_BATCH_MAX must be in [1,4096]")
	}
	if cfg.PresenceLastSeenBatchWait <= 0 || cfg.PresenceLastSeenBatchWait > 5*time.Second {
		return Config{}, fmt.Errorf("TELESRV_PRESENCE_LAST_SEEN_BATCH_WAIT must be greater than zero and at most 5s")
	}
	if cfg.PresenceLastSeenBatchQueue < cfg.PresenceLastSeenBatchMax || cfg.PresenceLastSeenBatchQueue > 1<<20 {
		return Config{}, fmt.Errorf("TELESRV_PRESENCE_LAST_SEEN_BATCH_QUEUE must be in [TELESRV_PRESENCE_LAST_SEEN_BATCH_MAX,1048576]")
	}
	if cfg.PresenceLastSeenBatchTimeout <= 0 || cfg.PresenceLastSeenBatchTimeout > 30*time.Second {
		return Config{}, fmt.Errorf("TELESRV_PRESENCE_LAST_SEEN_BATCH_TIMEOUT must be greater than zero and at most 30s")
	}
	if cfg.PresenceLastSeenDrainTimeout <= 0 || cfg.PresenceLastSeenDrainTimeout > time.Minute {
		return Config{}, fmt.Errorf("TELESRV_PRESENCE_LAST_SEEN_DRAIN_TIMEOUT must be greater than zero and at most 1m")
	}
	// The SIM-bind family verifies the fixed development code, which is only
	// delivered in development mode; enabling it with another provider would
	// silently degrade to SIM_BIND_UNAVAILABLE, so reject the combination.
	if cfg.SIMBind && cfg.PhoneCodeDeliveryProvider != "development" {
		return Config{}, fmt.Errorf("TELESRV_SIM_BIND_ENABLE requires TELESRV_PHONE_CODE_DELIVERY_PROVIDER=development")
	}
	return cfg, nil
}

func validateCustomFragmentConfig(cfg Config) error {
	if !cfg.CustomFragmentEnabled {
		return nil
	}
	if strings.TrimSpace(cfg.PublicLinkWebAddr) == "" {
		return fmt.Errorf("TELESRV_PUBLIC_LINK_WEB_ADDR is required when CustomFragment is enabled")
	}
	fragmentURL, err := url.Parse(strings.TrimSpace(cfg.CustomFragmentPublicBaseURL))
	if err != nil || fragmentURL.Scheme != "https" || fragmentURL.Host == "" {
		return fmt.Errorf("TELESRV_CUSTOM_FRAGMENT_PUBLIC_BASE_URL must be an absolute HTTPS URL")
	}
	if strings.TrimSpace(cfg.CustomFragmentSigningKeyFile) == "" || strings.TrimSpace(cfg.CustomFragmentGiftCollection) == "" {
		return fmt.Errorf("TELESRV_CUSTOM_FRAGMENT_SIGNING_KEY_FILE and TELESRV_CUSTOM_FRAGMENT_GIFT_COLLECTION are required")
	}
	if name := strings.TrimSpace(cfg.CustomFragmentCollectionName); name == "" || len(name) > 80 {
		return fmt.Errorf("TELESRV_CUSTOM_FRAGMENT_COLLECTION_NAME must be 1..80 bytes")
	}
	if cfg.CustomFragmentMintAmountNanoton < 40_000_000 || cfg.CustomFragmentMintAmountNanoton > 2_000_000_000 {
		return fmt.Errorf("TELESRV_CUSTOM_FRAGMENT_MINT_AMOUNT_NANOTON must be 40000000..2000000000")
	}
	if cfg.CustomFragmentSubwalletID < 0 || uint64(cfg.CustomFragmentSubwalletID) > uint64(math.MaxUint32) {
		return fmt.Errorf("TELESRV_CUSTOM_FRAGMENT_SUBWALLET_ID must be uint32")
	}
	if cfg.CustomFragmentAuthorizationTTL < time.Minute || cfg.CustomFragmentAuthorizationTTL > 15*time.Minute {
		return fmt.Errorf("TELESRV_CUSTOM_FRAGMENT_AUTHORIZATION_TTL must be 1m..15m")
	}
	configURL, err := url.Parse(strings.TrimSpace(cfg.CustomFragmentLiteserverConfigURL))
	if err != nil || configURL.Scheme != "https" || configURL.Host == "" {
		return fmt.Errorf("TELESRV_CUSTOM_FRAGMENT_LITESERVER_CONFIG_URL must be an absolute HTTPS URL")
	}
	return nil
}

func validateStarGiftClaimConfig(cfg Config) error {
	if !cfg.StarGiftClaimEnabled {
		return nil
	}
	if !cfg.CustomFragmentEnabled {
		return fmt.Errorf("TELESRV_STAR_GIFT_CLAIM_ENABLE requires CustomFragment")
	}
	if strings.TrimSpace(cfg.PublicLinkWebAddr) == "" {
		return fmt.Errorf("TELESRV_PUBLIC_LINK_WEB_ADDR is required when gift claim is enabled")
	}
	claimURL, err := url.Parse(strings.TrimSpace(cfg.StarGiftClaimPublicBaseURL))
	if err != nil || claimURL.Scheme != "https" || claimURL.Host == "" || claimURL.User != nil {
		return fmt.Errorf("TELESRV_STAR_GIFT_CLAIM_PUBLIC_BASE_URL must be an absolute HTTPS URL")
	}
	botID, _, ok := domain.ParseBotToken(strings.TrimSpace(cfg.StarGiftClaimBotToken))
	if !ok || botID != domain.GiftClaimBotUserID {
		return fmt.Errorf("TELESRV_STAR_GIFT_CLAIM_BOT_TOKEN must be %d:<secret>", domain.GiftClaimBotUserID)
	}
	if cfg.StarGiftClaimChallengeTTL < time.Minute || cfg.StarGiftClaimChallengeTTL > 15*time.Minute ||
		cfg.StarGiftClaimProofTTL < time.Minute || cfg.StarGiftClaimProofTTL > 15*time.Minute ||
		cfg.StarGiftClaimInitDataTTL < time.Minute || cfg.StarGiftClaimInitDataTTL > 24*time.Hour {
		return fmt.Errorf("TELESRV_STAR_GIFT_CLAIM_*_TTL is outside the supported range")
	}
	if cfg.StarGiftClaimTestEnabled {
		if !cfg.CustomFragmentEnabled {
			return fmt.Errorf("TELESRV_STAR_GIFT_CLAIM_TEST_ENABLE requires CustomFragment")
		}
		testURL, err := url.Parse(strings.TrimSpace(cfg.StarGiftClaimTestPublicBaseURL))
		if err != nil || testURL.Scheme != "https" || testURL.Host == "" || testURL.User != nil {
			return fmt.Errorf("TELESRV_STAR_GIFT_CLAIM_TEST_PUBLIC_BASE_URL must be an absolute HTTPS URL")
		}
		testBotID, _, ok := domain.ParseBotToken(strings.TrimSpace(cfg.StarGiftClaimTestBotToken))
		if !ok || testBotID != domain.GiftClaimTestBotUserID {
			return fmt.Errorf("TELESRV_STAR_GIFT_CLAIM_TEST_BOT_TOKEN must be %d:<secret>", domain.GiftClaimTestBotUserID)
		}
	}
	return nil
}

func validateBlobStorageConfig(cfg Config) error {
	if cfg.StorageMinFreeBytes < 0 {
		return fmt.Errorf("TELESRV_STORAGE_MIN_FREE_BYTES must be non-negative")
	}
	if cfg.StorageMaxTotalBytes < 0 {
		return fmt.Errorf("TELESRV_STORAGE_MAX_TOTAL_BYTES must be non-negative")
	}
	if cfg.StorageLowSpaceGuardEnable && cfg.StorageUsageRefreshInterval <= 0 {
		return fmt.Errorf("TELESRV_STORAGE_USAGE_REFRESH_INTERVAL must be positive when storage capacity guard is enabled")
	}
	switch cfg.BlobBackendKind {
	case string(domain.MediaBackendLocalFS):
		if strings.TrimSpace(cfg.BlobDir) == "" {
			return fmt.Errorf("TELESRV_BLOB_DIR is required when TELESRV_BLOB_BACKEND=localfs")
		}
	case string(domain.MediaBackendS3):
		if strings.TrimSpace(cfg.BlobStagingDir) == "" {
			return fmt.Errorf("TELESRV_BLOB_STAGING_DIR is required when TELESRV_BLOB_BACKEND=s3")
		}
		if cfg.S3Endpoint == "" || strings.Contains(cfg.S3Endpoint, "://") {
			return fmt.Errorf("TELESRV_S3_ENDPOINT must be host[:port] without a URL scheme when TELESRV_BLOB_BACKEND=s3")
		}
		if cfg.S3Bucket == "" {
			return fmt.Errorf("TELESRV_S3_BUCKET is required when TELESRV_BLOB_BACKEND=s3")
		}
		if strings.TrimSpace(cfg.S3AccessKeyID) == "" || strings.TrimSpace(cfg.S3SecretAccessKey) == "" {
			return fmt.Errorf("TELESRV_S3_ACCESS_KEY_ID and TELESRV_S3_SECRET_ACCESS_KEY are required when TELESRV_BLOB_BACKEND=s3")
		}
	default:
		return fmt.Errorf("TELESRV_BLOB_BACKEND must be localfs or s3, got %q", cfg.BlobBackendKind)
	}
	return nil
}

func parsePremiumPlans(raw string) ([]domain.PremiumPlan, error) {
	parts := strings.Split(strings.TrimSpace(raw), ",")
	if len(parts) == 0 {
		return nil, fmt.Errorf("at least one plan is required")
	}
	plans := make([]domain.PremiumPlan, 0, len(parts))
	seen := make(map[int]struct{}, len(parts))
	for index, item := range parts {
		fields := strings.Split(strings.TrimSpace(item), ":")
		if len(fields) != 3 {
			return nil, fmt.Errorf("plan %q must use months:days:stars", item)
		}
		months, errMonths := strconv.Atoi(strings.TrimSpace(fields[0]))
		days, errDays := strconv.Atoi(strings.TrimSpace(fields[1]))
		amount, errAmount := strconv.ParseInt(strings.TrimSpace(fields[2]), 10, 64)
		if errMonths != nil || errDays != nil || errAmount != nil ||
			months <= 0 || days <= 0 || amount <= 0 {
			return nil, fmt.Errorf("plan %q contains a non-positive integer", item)
		}
		if _, exists := seen[months]; exists {
			return nil, fmt.Errorf("duplicate %d-month plan", months)
		}
		seen[months] = struct{}{}
		plan := domain.PremiumPlan{
			Months: months, DurationDays: days, AmountStars: amount,
			Enabled: true, SortOrder: (index + 1) * 10,
			Label: fmt.Sprintf("%d months", months), Version: 1,
		}
		if !plan.Valid() {
			return nil, fmt.Errorf("plan %q exceeds Premium catalog bounds", item)
		}
		plans = append(plans, plan)
	}
	return plans, nil
}

// parseStarsTopupTiers parses the Stars catalog in USD minor units, e.g.
// "1000:99,2500:199". The active provider re-prices it into its own currency.
func parseStarsTopupTiers(raw string) ([]domain.StarsTopupTier, error) {
	parts := strings.Split(strings.TrimSpace(raw), ",")
	if len(parts) == 0 {
		return nil, fmt.Errorf("at least one tier is required")
	}
	tiers := make([]domain.StarsTopupTier, 0, len(parts))
	seen := make(map[int64]struct{}, len(parts))
	for _, item := range parts {
		fields := strings.Split(strings.TrimSpace(item), ":")
		if len(fields) != 2 {
			return nil, fmt.Errorf("tier %q must use stars:usd_cents", item)
		}
		stars, errStars := strconv.ParseInt(strings.TrimSpace(fields[0]), 10, 64)
		amount, errAmount := strconv.ParseInt(strings.TrimSpace(fields[1]), 10, 64)
		if errStars != nil || errAmount != nil || stars <= 0 || amount <= 0 {
			return nil, fmt.Errorf("tier %q contains a non-positive integer", item)
		}
		if _, exists := seen[stars]; exists {
			return nil, fmt.Errorf("duplicate %d-star tier", stars)
		}
		seen[stars] = struct{}{}
		tiers = append(tiers, domain.StarsTopupTier{Stars: stars, Currency: "USD", Amount: amount})
	}
	return tiers, nil
}

// knownPaymentProviders is the default TELESRV_PAYMENT_PROVIDERS list: every
// gateway the server can build. A gateway named here but missing its required
// credentials is skipped by its factory, so the default is safe.
var knownPaymentProviders = []string{
	"cryptobot", "heleket", "platega", "stripe",
	"yookassa", "tribute", "mulenpay", "pal24", "wata",
	"cloudpayments", "freekassa", "kassa_ai", "riopay", "severpay",
	"rollypay", "overpay", "aurapay", "etoplatezhi", "antilopay",
	"jupiter", "cispay", "tabpay", "anore", "payhot",
	"paritypay", "donut", "lava", "cashera", "2328", "paypal",
	"mollie", "adyen", "checkoutcom", "square",
	"cryptomus", "coingate", "nowpayments", "opennode",
	"alipay", "wechatpay", "nano",
}

// loadPaymentProviderConfigs resolves each enabled provider's settings from the
// TELESRV_PAYMENT_<NAME>_* environment namespace. Process environment wins over
// the config file, matching envOr.
func loadPaymentProviderConfigs(fileEnv envSource) []PaymentProviderConfig {
	names := fileEnv.envListOr("TELESRV_PAYMENT_PROVIDERS", knownPaymentProviders)
	out := make([]PaymentProviderConfig, 0, len(names))
	seen := make(map[string]struct{}, len(names))
	for _, raw := range names {
		name := strings.ToLower(strings.TrimSpace(raw))
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, PaymentProviderConfig{
			Name:     name,
			Settings: collectPaymentSettings(name, fileEnv),
		})
	}
	return out
}

func collectPaymentSettings(name string, fileEnv envSource) map[string]string {
	prefix := "TELESRV_PAYMENT_" + providerEnvSuffix(name) + "_"
	settings := make(map[string]string)
	add := func(key, value string, overwrite bool) {
		if !strings.HasPrefix(key, prefix) {
			return
		}
		suffix := strings.ToLower(strings.TrimPrefix(key, prefix))
		if suffix == "" {
			return
		}
		if _, exists := settings[suffix]; exists && !overwrite {
			return
		}
		settings[suffix] = strings.TrimSpace(value)
	}
	// Process environment has the higher precedence.
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		add(key, value, true)
	}
	for key, value := range fileEnv {
		add(key, value, false)
	}
	return settings
}

func normalizeDefaultCountryCode(raw string) (string, error) {
	code := strings.ToUpper(strings.TrimSpace(raw))
	if len(code) != 2 || code[0] < 'A' || code[0] > 'Z' || code[1] < 'A' || code[1] > 'Z' {
		return "", fmt.Errorf("must be a two-letter ISO 3166-1 alpha-2 code")
	}
	region, err := language.ParseRegion(code)
	if err != nil || !region.IsCountry() {
		return "", fmt.Errorf("must identify a country or autonomous area")
	}
	return region.String(), nil
}

func normalizeAdvertiseIP(raw string) (string, error) {
	addr, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("must be an IPv4 or IPv6 address: %w", err)
	}
	addr = addr.Unmap()
	if addr.IsUnspecified() || addr.IsMulticast() || addr.Zone() != "" {
		return "", fmt.Errorf("must be a unicast address usable by clients")
	}
	return addr.String(), nil
}

// validateGeoIPConfig validates the session geo-attribution backend chain. When no endpoint is configured
// everything is allowed -- the session list keeps returning the "Unknown" placeholder text, which is the
// expected behavior when disabled and should not keep the service from starting.
func validateGeoIPConfig(cfg Config) error {
	configured := 0
	for index, endpoint := range cfg.GeoIPEndpoints {
		if strings.TrimSpace(endpoint) == "" {
			continue
		}
		configured++
		if !strings.Contains(endpoint, "{ip}") {
			return fmt.Errorf("TELESRV_GEOIP_ENDPOINTS entry %d must contain the {ip} placeholder", index+1)
		}
		parsed, err := url.Parse(strings.TrimSpace(endpoint))
		if err != nil {
			return fmt.Errorf("TELESRV_GEOIP_ENDPOINTS entry %d is not a valid URL", index+1)
		}
		if parsed.Scheme != "http" && parsed.Scheme != "https" {
			return fmt.Errorf("TELESRV_GEOIP_ENDPOINTS entry %d must use http or https", index+1)
		}
		if parsed.Host == "" {
			return fmt.Errorf("TELESRV_GEOIP_ENDPOINTS entry %d must include a host", index+1)
		}
	}
	// An all-blank list is equivalent to disabled and should not drag in all the numeric checks below.
	if configured == 0 {
		return nil
	}
	// Upstreams respond normally in 0.6~1.3s. Allowing 10s or more indicates a mis-set value (e.g. mistakenly
	// parsed as a duration string); in that case every resolution batch burns the whole budget before falling
	// back to Unknown.
	if cfg.GeoIPTimeout <= 0 || cfg.GeoIPTimeout > 10*time.Second {
		return fmt.Errorf("TELESRV_GEOIP_TIMEOUT must be greater than zero and at most 10s")
	}
	if cfg.GeoIPConcurrency <= 0 || cfg.GeoIPConcurrency > 32 {
		return fmt.Errorf("TELESRV_GEOIP_CONCURRENCY must be 1..32")
	}
	// The negative cache must be markedly shorter than the positive cache: after a negative entry expires only
	// the failed resolution should be retried, whereas matching the positive cache equals freezing that IP until
	// the next day on a single rate limit.
	if cfg.GeoIPNegativeTTL <= 0 || cfg.GeoIPCacheTTL <= 0 || cfg.GeoIPNegativeTTL >= cfg.GeoIPCacheTTL {
		return fmt.Errorf("TELESRV_GEOIP_NEGATIVE_TTL must be greater than zero and shorter than TELESRV_GEOIP_CACHE_TTL")
	}
	if cfg.GeoIPCacheSize <= 0 || cfg.GeoIPCacheSize > 1_000_000 {
		return fmt.Errorf("TELESRV_GEOIP_CACHE_SIZE must be 1..1000000")
	}
	if cfg.GeoIPRateLimitThreshold <= 0 || cfg.GeoIPRateLimitThreshold > 100 {
		return fmt.Errorf("TELESRV_GEOIP_RATE_LIMIT_THRESHOLD must be 1..100")
	}
	if cfg.GeoIPRateLimitCooldown <= 0 || cfg.GeoIPRateLimitCooldown > time.Hour {
		return fmt.Errorf("TELESRV_GEOIP_RATE_LIMIT_COOLDOWN must be greater than zero and at most 1h")
	}
	// The down/unreachable window must be shorter than the rate-limit window: a backend merely flickering should
	// not stay offline longer than the quota window.
	if cfg.GeoIPDownThreshold <= 0 || cfg.GeoIPDownThreshold > 100 {
		return fmt.Errorf("TELESRV_GEOIP_DOWN_THRESHOLD must be 1..100")
	}
	if cfg.GeoIPDownCooldown <= 0 || cfg.GeoIPDownCooldown > cfg.GeoIPRateLimitCooldown {
		return fmt.Errorf("TELESRV_GEOIP_DOWN_COOLDOWN must be greater than zero and at most TELESRV_GEOIP_RATE_LIMIT_COOLDOWN")
	}
	return nil
}

// validateServerlessConfig keeps the optional Telegram Serverless management
// API from starting in a shape it cannot serve: it needs the public-link
// listener to be mounted on, a usable path prefix, an origin-shaped public base
// URL, and a well-formed bootstrap token.
func validateServerlessConfig(cfg Config) error {
	if !cfg.ServerlessEnabled {
		return nil
	}
	if strings.TrimSpace(cfg.PublicLinkWebAddr) == "" {
		return fmt.Errorf("TELESRV_SERVERLESS_ENABLE requires TELESRV_PUBLIC_LINK_WEB_ADDR")
	}
	basePath := strings.TrimSpace(cfg.ServerlessBasePath)
	if basePath == "" || !strings.HasPrefix(basePath, "/") || strings.HasSuffix(basePath, "/") ||
		strings.ContainsAny(basePath, " \t") || strings.Contains(basePath, "//") {
		return fmt.Errorf("TELESRV_SERVERLESS_BASE_PATH must be an absolute path without a trailing slash, e.g. /serverless")
	}
	siteBasePath := strings.TrimSpace(cfg.ServerlessSiteBasePath)
	if siteBasePath == "" {
		siteBasePath = "/app"
	}
	if !strings.HasPrefix(siteBasePath, "/") || strings.HasSuffix(siteBasePath, "/") ||
		strings.ContainsAny(siteBasePath, " \t") || strings.Contains(siteBasePath, "//") {
		return fmt.Errorf("TELESRV_SERVERLESS_SITE_BASE_PATH must be an absolute path without a trailing slash, e.g. /app")
	}
	if siteBasePath == basePath ||
		strings.HasPrefix(siteBasePath, basePath+"/") ||
		strings.HasPrefix(basePath, siteBasePath+"/") {
		return fmt.Errorf("TELESRV_SERVERLESS_SITE_BASE_PATH must not overlap TELESRV_SERVERLESS_BASE_PATH")
	}
	if publicBase := strings.TrimSpace(cfg.ServerlessPublicBaseURL); publicBase != "" {
		u, err := url.Parse(publicBase)
		if err != nil || u.User != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" ||
			(u.Path != "" && u.Path != "/") {
			return fmt.Errorf("TELESRV_SERVERLESS_PUBLIC_BASE_URL must be an absolute origin URL")
		}
		if u.Scheme != "https" && u.Scheme != "http" {
			return fmt.Errorf("TELESRV_SERVERLESS_PUBLIC_BASE_URL must use https or http")
		}
	}
	if token := strings.TrimSpace(cfg.ServerlessToken); token != "" {
		if _, _, ok := parseServerlessToken(token); !ok {
			return fmt.Errorf("TELESRV_SERVERLESS_TOKEN must have the form app<id>:<secret>")
		}
	}
	switch cfg.ServerlessEngine {
	case "stub", "node":
	default:
		return fmt.Errorf("TELESRV_SERVERLESS_ENGINE must be stub or node")
	}
	switch cfg.ServerlessStore {
	case "memory", "postgres":
	default:
		return fmt.Errorf("TELESRV_SERVERLESS_STORE must be memory or postgres")
	}
	return nil
}

// parseServerlessToken validates a CLI access token "app<id>:<secret>". The
// format lives in domain so this and the management API cannot drift.
func parseServerlessToken(token string) (appID, secret string, ok bool) {
	return domain.ParseBotCLIToken(token)
}

func validateTrustedProxyConfig(cfg Config) error {
	for _, raw := range cfg.TelegramLoginTrustedProxyCIDRs {
		if _, err := netip.ParsePrefix(strings.TrimSpace(raw)); err != nil {
			return fmt.Errorf("TELESRV_TELEGRAM_LOGIN_TRUSTED_PROXY_CIDRS contains invalid CIDR %q: %w", raw, err)
		}
	}
	for _, raw := range cfg.TrustedProxyCIDRs {
		if _, err := netip.ParsePrefix(strings.TrimSpace(raw)); err != nil {
			return fmt.Errorf("TELESRV_TRUSTED_PROXY_CIDRS contains invalid CIDR %q: %w", raw, err)
		}
	}
	return nil
}

func validateTelegramLoginConfig(cfg Config) error {
	if !cfg.TelegramLoginEnabled {
		return nil
	}
	if strings.TrimSpace(cfg.PublicLinkWebAddr) == "" {
		return fmt.Errorf("TELESRV_TELEGRAM_LOGIN_ENABLE requires TELESRV_PUBLIC_LINK_WEB_ADDR")
	}
	issuer, err := url.Parse(strings.TrimSpace(cfg.TelegramLoginIssuer))
	if err != nil || issuer.User != nil || issuer.Host == "" || issuer.RawQuery != "" || issuer.Fragment != "" ||
		(issuer.Path != "" && issuer.Path != "/") {
		return fmt.Errorf("TELESRV_TELEGRAM_LOGIN_ISSUER must be an absolute origin URL")
	}
	switch issuer.Scheme {
	case "https":
	case "http":
		if !cfg.TelegramLoginAllowHTTP {
			return fmt.Errorf("TELESRV_TELEGRAM_LOGIN_ISSUER http requires TELESRV_TELEGRAM_LOGIN_ALLOW_HTTP=true")
		}
	default:
		return fmt.Errorf("TELESRV_TELEGRAM_LOGIN_ISSUER must use https")
	}
	if strings.TrimSpace(cfg.TelegramLoginSigningKeysFile) == "" || strings.TrimSpace(cfg.TelegramLoginCodeKeysFile) == "" || strings.TrimSpace(cfg.TelegramLoginSecretPepperFile) == "" {
		return fmt.Errorf("TELESRV_TELEGRAM_LOGIN_* key and pepper files are required")
	}
	if cfg.TelegramLoginRequestTTL < time.Minute || cfg.TelegramLoginRequestTTL > 15*time.Minute ||
		cfg.TelegramLoginCodeTTL < 30*time.Second || cfg.TelegramLoginCodeTTL > 10*time.Minute ||
		cfg.TelegramLoginIDTokenTTL < time.Minute || cfg.TelegramLoginIDTokenTTL > 24*time.Hour {
		return fmt.Errorf("TELESRV_TELEGRAM_LOGIN TTL values are outside their bounded ranges")
	}
	if cfg.TelegramLoginRetention < time.Hour || cfg.TelegramLoginRetention > 90*24*time.Hour ||
		cfg.TelegramLoginSweepInterval < 10*time.Second || cfg.TelegramLoginSweepInterval > time.Hour ||
		cfg.TelegramLoginSweepBatch <= 0 || cfg.TelegramLoginSweepBatch > 1000 {
		return fmt.Errorf("TELESRV_TELEGRAM_LOGIN retention must be 1h..90d, sweep interval 10s..1h, and sweep batch 1..1000")
	}
	return nil
}

// parseTONConfig reads the real-chain settings. TON defaults to disabled and
// offline: leaving every TELESRV_TON_* variable unset keeps the wallet on the
// local ledger. Parse errors and an invalid configuration fail startup even
// while disabled, so a typo is not silently ignored until the day it is enabled.
func parseTONConfig(env envSource) (ton.Config, bool, error) {
	enabled := env.envBoolOr("TELESRV_TON_ENABLE", false)
	cfg := ton.DefaultConfig()
	if network := strings.ToLower(strings.TrimSpace(env.envOr("TELESRV_TON_NETWORK", string(ton.NetworkMainnet)))); network != "" {
		cfg.Network = ton.Network(network)
	}
	cfg.UsePublicPool = env.envBoolOr("TELESRV_TON_USE_PUBLIC_POOL", true)
	cfg.ConfigURL = strings.TrimSpace(env.envAllowEmptyOr("TELESRV_TON_CONFIG_URL", ""))
	for _, raw := range env.envListOr("TELESRV_TON_LITESERVERS", nil) {
		ep, err := ton.ParseEndpoint(raw)
		if err != nil {
			return ton.Config{}, false, err
		}
		cfg.Liteservers = append(cfg.Liteservers, ep)
	}
	cfg.ConnectTimeout = env.envDurationOr("TELESRV_TON_CONNECT_TIMEOUT", ton.DefaultConnectTimeout)
	cfg.RequestTimeout = env.envDurationOr("TELESRV_TON_REQUEST_TIMEOUT", ton.DefaultRequestTimeout)
	maxRetries, err := envIntStrict(env, "TELESRV_TON_MAX_RETRIES", 2)
	if err != nil {
		return ton.Config{}, false, err
	}
	cfg.MaxRetries = maxRetries
	cfg.RetryTimeout = env.envDurationOr("TELESRV_TON_RETRY_TIMEOUT", 4*time.Second)
	forward, err := envInt64Strict(env, "TELESRV_TON_GAS_FORWARD_NANOTON", 0)
	if err != nil {
		return ton.Config{}, false, err
	}
	sendMode, err := envIntStrict(env, "TELESRV_TON_GAS_SEND_MODE", 3)
	if err != nil {
		return ton.Config{}, false, err
	}
	if sendMode < 0 || sendMode > 255 {
		return ton.Config{}, false, fmt.Errorf("TELESRV_TON_GAS_SEND_MODE must be 0..255")
	}
	maxFee, err := envInt64Strict(env, "TELESRV_TON_GAS_MAX_FEE_NANOTON", 50_000_000)
	if err != nil {
		return ton.Config{}, false, err
	}
	cfg.Gas = ton.GasPolicy{
		ForwardNanoton: forward,
		SendMode:       uint8(sendMode),
		Bounce:         env.envBoolOr("TELESRV_TON_GAS_BOUNCE", true),
		Expiry:         env.envDurationOr("TELESRV_TON_GAS_EXPIRY", 60*time.Second),
		MaxFeeNanoton:  maxFee,
	}
	cfg.GiftMarketAddress = strings.TrimSpace(env.envAllowEmptyOr("TELESRV_TON_GIFT_MARKET_ADDRESS", ""))
	cfg.StakingPoolAddress = strings.TrimSpace(env.envAllowEmptyOr("TELESRV_TON_STAKING_POOL", ""))
	abi, err := ton.ParseABIVersion(env.envAllowEmptyOr("TELESRV_TON_GIFT_MARKET_ABI", ""))
	if err != nil {
		return ton.Config{}, false, fmt.Errorf("TELESRV_TON_GIFT_MARKET_ABI: %w", err)
	}
	cfg.GiftMarketABI = abi
	cfg.AuctionAddress = strings.TrimSpace(env.envAllowEmptyOr("TELESRV_TON_AUCTION_ADDRESS", ""))
	auctionOpenValue, err := envInt64Strict(env, "TELESRV_TON_AUCTION_OPEN_VALUE_NANOTON", 50_000_000)
	if err != nil {
		return ton.Config{}, false, err
	}
	cfg.AuctionOpenValueNanoton = auctionOpenValue
	if err := cfg.Validate(); err != nil {
		return ton.Config{}, false, fmt.Errorf("TELESRV_TON_*: %w", err)
	}
	return cfg, enabled, nil
}

// parseOnrampProviders reads the TELESRV_ONRAMP_PROVIDERS JSON array. An empty
// value disables the on-ramp surface (the methods fail closed).
func parseOnrampProviders(env envSource) ([]OnrampProviderConfig, error) {
	raw := strings.TrimSpace(env.envAllowEmptyOr("TELESRV_ONRAMP_PROVIDERS", ""))
	if raw == "" {
		return nil, nil
	}
	var providers []OnrampProviderConfig
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&providers); err != nil {
		return nil, fmt.Errorf("TELESRV_ONRAMP_PROVIDERS: %w", err)
	}
	seen := make(map[string]struct{}, len(providers))
	for i, p := range providers {
		if strings.TrimSpace(p.ID) == "" || strings.TrimSpace(p.Currency) == "" || len(p.Crypto) == 0 {
			return nil, fmt.Errorf("TELESRV_ONRAMP_PROVIDERS[%d] needs id, currency and crypto", i)
		}
		if p.NanotonPerUnit < 0 {
			return nil, fmt.Errorf("TELESRV_ONRAMP_PROVIDERS[%d].nanoton_per_unit must not be negative", i)
		}
		key := strings.ToLower(strings.TrimSpace(p.ID))
		if _, dup := seen[key]; dup {
			return nil, fmt.Errorf("TELESRV_ONRAMP_PROVIDERS[%d] duplicates provider id %q", i, p.ID)
		}
		seen[key] = struct{}{}
	}
	return providers, nil
}

// parseNewsFeedMode maps TELESRV_NEWS_FEED to a NewsFeedMode. An unset value
// defaults to enabled; an unrecognised value is a configuration error rather
// than a silent fail-open, because this key gates an access policy.
func parseNewsFeedMode(value string) (domain.NewsFeedMode, error) {
	if strings.TrimSpace(value) == "" {
		return domain.NewsFeedEnabled, nil
	}
	if mode, ok := domain.ParseNewsFeedMode(value); ok {
		return mode, nil
	}
	return "", fmt.Errorf("invalid TELESRV_NEWS_FEED %q: want enabled, premium or disabled", value)
}

func envIntStrict(env envSource, key string, def int) (int, error) {
	raw := strings.TrimSpace(env.envAllowEmptyOr(key, ""))
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be a base-10 integer: %w", key, err)
	}
	return n, nil
}

func envInt64Strict(env envSource, key string, def int64) (int64, error) {
	raw := strings.TrimSpace(env.envAllowEmptyOr(key, ""))
	if raw == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s must be a base-10 int64: %w", key, err)
	}
	return n, nil
}

func validateTONConfig(cfg Config) error {
	if !cfg.TONEnabled {
		return nil
	}
	// A real-chain wallet without server custody cannot sign a transfer, so
	// enabling the chain without the wallet state directory is a half-state.
	if cfg.WalletStateDir == "" {
		return fmt.Errorf("TELESRV_TON_ENABLE requires TELESRV_WALLET_STATE_DIR")
	}
	return cfg.TON.Validate()
}

func validateWalletConfig(cfg Config) error {
	if cfg.WalletInternalTransfers && cfg.StarGiftTONStartingGrant != 0 {
		return fmt.Errorf("TELESRV_WALLET_INTERNAL_TRANSFERS requires TELESRV_STARGIFT_TON_STARTING_GRANT=0; per-account starting grants cannot be pooled through transfers")
	}
	// An empty wallet directory disables the wallet, in which case the key file need not exist; when enabled the
	// private-key master key path must be given, otherwise wallet state would be written in a form whose plaintext
	// risk is unacceptable.
	if cfg.WalletStateDir == "" {
		if cfg.WalletInternalTransfers {
			return fmt.Errorf("TELESRV_WALLET_INTERNAL_TRANSFERS requires TELESRV_WALLET_STATE_DIR")
		}
		if cfg.WalletToncenterAPIKey != "" {
			return fmt.Errorf("TELESRV_WALLET_TONCENTER_API_KEY requires TELESRV_WALLET_STATE_DIR")
		}
		return nil
	}
	if strings.TrimSpace(cfg.WalletKeyFile) == "" {
		return fmt.Errorf("TELESRV_WALLET_KEY_FILE must be set when TELESRV_WALLET_STATE_DIR is set")
	}
	if filepath.Clean(cfg.WalletStateDir) == string(filepath.Separator) {
		return fmt.Errorf("TELESRV_WALLET_STATE_DIR must not be the filesystem root")
	}
	return nil
}

func validateStarGiftConfig(cfg Config) error {
	if cfg.StarGiftSweepInterval <= 0 || cfg.StarGiftSweepBatch <= 0 || cfg.StarGiftSweepBatch > 10000 {
		return fmt.Errorf("TELESRV_STARGIFT_SWEEP_INTERVAL must be positive and TELESRV_STARGIFT_SWEEP_BATCH must be 1..10000")
	}
	if cfg.StarGiftTONStartingGrant < 0 {
		return fmt.Errorf("TELESRV_STARGIFT_TON_STARTING_GRANT must be non-negative")
	}
	if strings.TrimSpace(cfg.StartingGrantPepperFile) == "" {
		return fmt.Errorf("TELESRV_STARS_STARTING_GRANT_PEPPER_FILE must not be empty")
	}
	if cfg.StartingGrantMaxPerAddress < 0 {
		return fmt.Errorf("TELESRV_STARS_STARTING_GRANT_MAX_PER_ADDRESS must be non-negative")
	}
	if cfg.StartingGrantWindow <= 0 {
		return fmt.Errorf("TELESRV_STARS_STARTING_GRANT_WINDOW must be positive")
	}
	if cfg.StarGiftTransferStars < 0 || cfg.StarGiftDropOriginalDetailsStars < 0 || cfg.StarGiftOfferMinStars < 0 {
		return fmt.Errorf("TELESRV_STARGIFT_TRANSFER_STARS, TELESRV_STARGIFT_DROP_DETAILS_STARS and TELESRV_STARGIFT_OFFER_MIN_STARS must be non-negative")
	}
	if cfg.StarGiftExportDelay < 0 || cfg.StarGiftTransferDelay < 0 || cfg.StarGiftResellDelay < 0 || cfg.StarGiftCraftDelay < 0 {
		return fmt.Errorf("TELESRV_STARGIFT lifecycle delays must be non-negative")
	}
	const maxProtocolDelay = time.Duration(1<<31-1) * time.Second
	if cfg.StarGiftExportDelay > maxProtocolDelay || cfg.StarGiftTransferDelay > maxProtocolDelay ||
		cfg.StarGiftResellDelay > maxProtocolDelay || cfg.StarGiftCraftDelay > maxProtocolDelay {
		return fmt.Errorf("TELESRV_STARGIFT lifecycle delays exceed the protocol int32 date range")
	}
	if cfg.StarGiftCraftChancePermille < 0 || cfg.StarGiftCraftChancePermille > 1000 {
		return fmt.Errorf("TELESRV_STARGIFT_CRAFT_CHANCE_PERMILLE must be 0..1000")
	}
	if cfg.StarGiftStarsProceedsPermille < 0 || cfg.StarGiftStarsProceedsPermille > 1000 ||
		cfg.StarGiftTONProceedsPermille < 0 || cfg.StarGiftTONProceedsPermille > 1000 {
		return fmt.Errorf("TELESRV_STARGIFT_*_PROCEEDS_PERMILLE must be 0..1000")
	}
	return nil
}

// AccountRatingWeights renders the configured composite rating formula. It is
// the single conversion point between env keys and the domain formula, so the
// app service and the admin explanation always use the same numbers.
func (c Config) AccountRatingWeights() domain.AccountRatingWeights {
	return domain.AccountRatingWeights{
		StarsReceivedPermille: c.RatingWeightStarsReceivedPermille,
		StarsSpentPermille:    c.RatingWeightStarsSpentPermille,
		PerMessageSent:        c.RatingWeightMessageSent,
		PerAccountAgeDay:      c.RatingWeightAccountAgeDay,
		PerGiftReceived:       c.RatingWeightGiftReceived,
		PerModerationCase:     c.RatingWeightModerationCase,
		ScamPenalty:           c.RatingWeightScamPenalty,
		FakePenalty:           c.RatingWeightFakePenalty,
		ActivityCap:           c.RatingActivityCap,
	}
}

// validateAccountRatingConfig rejects a formula or worker cadence that cannot
// produce a reproducible rating. Weights are validated even when the feature is
// disabled: enabling it later must not be the moment a typo is discovered.
func validateAccountRatingConfig(cfg Config) error {
	if err := cfg.AccountRatingWeights().Validate(); err != nil {
		return fmt.Errorf("TELESRV_RATING_WEIGHT_* and TELESRV_RATING_ACTIVITY_CAP must be non-negative: %w", err)
	}
	if cfg.RatingPendingDelay < 0 {
		return fmt.Errorf("TELESRV_RATING_PENDING_DELAY must be non-negative")
	}
	const maxRatingPendingDelay = 30 * 24 * time.Hour
	if cfg.RatingPendingDelay > maxRatingPendingDelay {
		return fmt.Errorf("TELESRV_RATING_PENDING_DELAY must not exceed 720h")
	}
	if cfg.RatingRecomputeInterval <= 0 {
		return fmt.Errorf("TELESRV_RATING_RECOMPUTE_INTERVAL must be positive")
	}
	if cfg.RatingStaleAfter <= 0 {
		return fmt.Errorf("TELESRV_RATING_STALE_AFTER must be positive")
	}
	if cfg.RatingRecomputeBatch <= 0 || cfg.RatingRecomputeBatch > 10000 {
		return fmt.Errorf("TELESRV_RATING_RECOMPUTE_BATCH must be 1..10000")
	}
	return nil
}

// adminPermissionAll is the wildcard permission: a session or token carrying it
// may perform every admin action.
const adminPermissionAll = "*"

// validateVerificationConfig rejects a verification policy that cannot be
// enforced, for both mechanisms: the operator-granted platform badge and the
// third-party bot verification marks. It runs even when either feature is
// disabled, so enabling it later is not the moment a typo is discovered.
func validateVerificationConfig(cfg Config) error {
	if cfg.VerificationRejectCooldown < 0 {
		return fmt.Errorf("TELESRV_VERIFICATION_REJECT_COOLDOWN must be non-negative")
	}
	const maxVerificationRejectCooldown = 365 * 24 * time.Hour
	if cfg.VerificationRejectCooldown > maxVerificationRejectCooldown {
		return fmt.Errorf("TELESRV_VERIFICATION_REJECT_COOLDOWN must not exceed 8760h")
	}
	if cfg.VerificationApplyRateLimit < 0 || cfg.VerificationBotRateLimit < 0 {
		return fmt.Errorf("TELESRV_VERIFICATION_APPLY_RATE_LIMIT and TELESRV_VERIFICATION_BOT_RATE_LIMIT must be non-negative")
	}
	if cfg.VerificationApplyRateWindow < 0 || cfg.VerificationBotRateWindow < 0 {
		return fmt.Errorf("TELESRV_VERIFICATION_APPLY_RATE_WINDOW and TELESRV_VERIFICATION_BOT_RATE_WINDOW must be non-negative")
	}
	// A positive limit with a zero window is not "unlimited", it is a limiter that
	// can never refill: reject it instead of shipping a permanent lockout.
	if cfg.VerificationApplyRateLimit > 0 && cfg.VerificationApplyRateWindow <= 0 {
		return fmt.Errorf("TELESRV_VERIFICATION_APPLY_RATE_WINDOW must be positive when TELESRV_VERIFICATION_APPLY_RATE_LIMIT is set")
	}
	if cfg.VerificationBotRateLimit > 0 && cfg.VerificationBotRateWindow <= 0 {
		return fmt.Errorf("TELESRV_VERIFICATION_BOT_RATE_WINDOW must be positive when TELESRV_VERIFICATION_BOT_RATE_LIMIT is set")
	}
	if cfg.VerificationNotifyInterval <= 0 {
		return fmt.Errorf("TELESRV_VERIFICATION_NOTIFY_INTERVAL must be positive")
	}
	if cfg.VerificationNotifyBatch <= 0 || cfg.VerificationNotifyBatch > 500 {
		return fmt.Errorf("TELESRV_VERIFICATION_NOTIFY_BATCH must be 1..500")
	}
	if cfg.BroadcastWorkerInterval <= 0 {
		return fmt.Errorf("TELESRV_BROADCAST_WORKER_INTERVAL must be positive")
	}
	if cfg.BroadcastWorkerLease <= 0 || cfg.BroadcastWorkerLease > time.Hour {
		return fmt.Errorf("TELESRV_BROADCAST_WORKER_LEASE must be positive and at most 1h")
	}
	if cfg.BroadcastMaterializeBatch <= 0 || cfg.BroadcastMaterializeBatch > 1000 {
		return fmt.Errorf("TELESRV_BROADCAST_MATERIALIZE_BATCH must be 1..1000")
	}
	if cfg.BroadcastDeliveryBatch <= 0 || cfg.BroadcastDeliveryBatch > 500 {
		return fmt.Errorf("TELESRV_BROADCAST_DELIVERY_BATCH must be 1..500")
	}
	if cfg.VerificationMaxActivePerUser < 0 || cfg.VerificationMaxActivePerUser > 50 {
		return fmt.Errorf("TELESRV_VERIFICATION_MAX_ACTIVE_PER_USER must be 0..50")
	}
	// Third-party bot verification. The ceiling is the storage bound: a value above
	// it would be silently unreachable, and a configuration key that cannot do what
	// it says is worse than no key.
	if cfg.BotVerificationMaxPerVerifier < 0 {
		return fmt.Errorf("TELESRV_BOT_VERIFICATION_MAX_PER_VERIFIER must be non-negative")
	}
	if cfg.BotVerificationMaxPerVerifier > domain.MaxCustomVerificationsPerVerifier {
		return fmt.Errorf("TELESRV_BOT_VERIFICATION_MAX_PER_VERIFIER must not exceed %d", domain.MaxCustomVerificationsPerVerifier)
	}
	if cfg.BotVerificationRequestRateLimit < 0 {
		return fmt.Errorf("TELESRV_BOT_VERIFICATION_REQUEST_RATE_LIMIT must be non-negative")
	}
	if cfg.BotVerificationRequestRateWindow < 0 {
		return fmt.Errorf("TELESRV_BOT_VERIFICATION_REQUEST_RATE_WINDOW must be non-negative")
	}
	// Same trap as the official budget above: a positive limit with a zero window is
	// not "unlimited", it is a limiter that can never refill.
	if cfg.BotVerificationRequestRateLimit > 0 && cfg.BotVerificationRequestRateWindow <= 0 {
		return fmt.Errorf("TELESRV_BOT_VERIFICATION_REQUEST_RATE_WINDOW must be positive when TELESRV_BOT_VERIFICATION_REQUEST_RATE_LIMIT is set")
	}
	return nil
}

// validateAdminRBACConfig checks the panel/adminapi permission configuration.
// An unparsable permission name is refused rather than ignored: a silently
// dropped permission is either a lockout or an unintended grant.
func validateAdminRBACConfig(cfg Config) error {
	if len(cfg.AdminUIPermissions) == 0 {
		return fmt.Errorf("TELESRV_ADMIN_UI_PERMISSIONS must not be empty; use * to grant every permission")
	}
	for _, permission := range cfg.AdminUIPermissions {
		if !validAdminPermission(permission) {
			return fmt.Errorf("TELESRV_ADMIN_UI_PERMISSIONS contains invalid permission %q", permission)
		}
	}
	names := make(map[string]struct{}, len(cfg.AdminScopedTokens))
	tokens := make(map[string]struct{}, len(cfg.AdminScopedTokens))
	for _, scoped := range cfg.AdminScopedTokens {
		if _, dup := names[strings.ToLower(scoped.Name)]; dup {
			return fmt.Errorf("TELESRV_ADMIN_SCOPED_TOKENS has duplicate name %q", scoped.Name)
		}
		names[strings.ToLower(scoped.Name)] = struct{}{}
		if _, dup := tokens[scoped.Token]; dup {
			return fmt.Errorf("TELESRV_ADMIN_SCOPED_TOKENS reuses one token for several names")
		}
		tokens[scoped.Token] = struct{}{}
		if scoped.Token == cfg.AdminAPIToken && strings.TrimSpace(cfg.AdminAPIToken) != "" {
			return fmt.Errorf("TELESRV_ADMIN_SCOPED_TOKENS entry %q reuses TELESRV_ADMIN_API_TOKEN, which would silently widen it to every permission", scoped.Name)
		}
		if len(scoped.Permissions) == 0 {
			return fmt.Errorf("TELESRV_ADMIN_SCOPED_TOKENS entry %q has no permissions", scoped.Name)
		}
		for _, permission := range scoped.Permissions {
			if !validAdminPermission(permission) {
				return fmt.Errorf("TELESRV_ADMIN_SCOPED_TOKENS entry %q has invalid permission %q", scoped.Name, permission)
			}
		}
	}
	return nil
}

// parseAdminScopedTokens reads "name:token:perm1,perm2" entries separated by ';'.
//
// The shape is strict on purpose: the value carries credentials, and a
// half-understood entry must fail startup rather than produce a token whose
// rights nobody can predict. The permission list is the last field, so a token
// itself may not contain ':' -- which is also why it is validated here rather
// than being re-split later by a consumer.
func parseAdminScopedTokens(raw string) ([]AdminScopedToken, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	out := make([]AdminScopedToken, 0, 4)
	for _, entry := range strings.Split(raw, ";") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		parts := strings.Split(entry, ":")
		if len(parts) != 3 {
			return nil, fmt.Errorf("TELESRV_ADMIN_SCOPED_TOKENS entry %q must be name:token:perm1,perm2", entry)
		}
		name := strings.TrimSpace(parts[0])
		token := strings.TrimSpace(parts[1])
		if name == "" || token == "" {
			return nil, fmt.Errorf("TELESRV_ADMIN_SCOPED_TOKENS entry %q must carry a non-empty name and token", entry)
		}
		if strings.ContainsAny(token, " \t\r\n") {
			return nil, fmt.Errorf("TELESRV_ADMIN_SCOPED_TOKENS entry %q has whitespace inside its token", name)
		}
		permissions := make([]string, 0, 4)
		for _, permission := range strings.Split(parts[2], ",") {
			permission = strings.TrimSpace(permission)
			if permission == "" {
				continue
			}
			permissions = append(permissions, permission)
		}
		if len(permissions) == 0 {
			return nil, fmt.Errorf("TELESRV_ADMIN_SCOPED_TOKENS entry %q must list at least one permission", name)
		}
		out = append(out, AdminScopedToken{Name: name, Token: token, Permissions: permissions})
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// validAdminPermission accepts the wildcard and dotted/namespaced permission
// names such as "users.read" or "verification:decide".
func validAdminPermission(permission string) bool {
	if permission == adminPermissionAll {
		return true
	}
	if permission == "" || len(permission) > 64 {
		return false
	}
	for i := 0; i < len(permission); i++ {
		c := permission[i]
		switch {
		case c >= 'a' && c <= 'z':
		case c >= 'A' && c <= 'Z':
		case c >= '0' && c <= '9':
		case c == '_' || c == '-':
		case (c == '.' || c == ':') && i != 0 && i != len(permission)-1:
		case c == '*' && i == len(permission)-1 && i > 0 && (permission[i-1] == '.' || permission[i-1] == ':'):
			// A trailing "namespace.*" grants a whole namespace.
		default:
			return false
		}
	}
	return true
}

// validateCollectibleUsernameConfig checks the optional mint URL template. An
// empty template is the documented default (the public-link route is derived
// from TELESRV_PUBLIC_BASE_URL); a configured one must be a client-openable
// absolute http(s) URL that still fits the registry's url column.
func validateCollectibleUsernameConfig(cfg Config) error {
	template := strings.TrimSpace(cfg.CollectibleUsernameURLTemplate)
	if template == "" {
		return nil
	}
	if len(template)+domain.MaxCollectibleUsernameLength > domain.MaxCollectibleUsernameURLLength {
		return fmt.Errorf("TELESRV_COLLECTIBLE_USERNAME_URL_TEMPLATE is too long to hold a rendered username")
	}
	// Render the placeholder before parsing so a templated path segment is
	// validated in its final shape.
	rendered := strings.ReplaceAll(template, "{username}", "username")
	parsed, err := url.Parse(rendered)
	if err != nil || parsed.Host == "" || parsed.User != nil ||
		(parsed.Scheme != "http" && parsed.Scheme != "https") {
		return fmt.Errorf("TELESRV_COLLECTIBLE_USERNAME_URL_TEMPLATE must be an absolute http(s) URL without userinfo")
	}
	return nil
}

func validateRPCExecutionConfig(cfg Config) error {
	if cfg.MTProtoRPCDeliveryHookWorkers <= 0 ||
		cfg.MTProtoRPCDeliveryHookMaxPending < cfg.MTProtoRPCDeliveryHookWorkers {
		return fmt.Errorf("MTProto rpc delivery hook capacity must satisfy pending >= workers > 0: %d/%d",
			cfg.MTProtoRPCDeliveryHookMaxPending, cfg.MTProtoRPCDeliveryHookWorkers)
	}
	if cfg.MTProtoRPCExecutionMaxEntries <= 0 || cfg.MTProtoRPCExecutionAuthMaxEntries <= 0 ||
		cfg.MTProtoRPCExecutionSessionMaxEntries <= 0 {
		return fmt.Errorf("MTProto rpc execution entry limits must be positive")
	}
	if cfg.MTProtoRPCExecutionMaxEntries < cfg.MTProtoRPCExecutionAuthMaxEntries ||
		cfg.MTProtoRPCExecutionAuthMaxEntries < cfg.MTProtoRPCExecutionSessionMaxEntries {
		return fmt.Errorf("MTProto rpc execution entry hierarchy must satisfy global >= auth >= session: %d/%d/%d",
			cfg.MTProtoRPCExecutionMaxEntries, cfg.MTProtoRPCExecutionAuthMaxEntries, cfg.MTProtoRPCExecutionSessionMaxEntries)
	}
	if cfg.MTProtoRPCGlobalMaxTasks <= 0 || cfg.MTProtoRPCExecutionPendingPerAuth <= 0 ||
		cfg.MTProtoRPCExecutionPendingPerAuth > cfg.MTProtoRPCGlobalMaxTasks ||
		cfg.MTProtoRPCExecutionPendingPerAuth > cfg.MTProtoRPCExecutionAuthMaxEntries {
		return fmt.Errorf("MTProto rpc execution pending-per-auth %d must be positive and <= global pending %d and auth entries %d",
			cfg.MTProtoRPCExecutionPendingPerAuth, cfg.MTProtoRPCGlobalMaxTasks, cfg.MTProtoRPCExecutionAuthMaxEntries)
	}
	return nil
}

func validateASRConfig(cfg Config) error {
	if cfg.ASRURL == "" {
		return nil
	}
	if cfg.ASRTimeout <= 0 {
		return fmt.Errorf("TELESRV_ASR_TIMEOUT must be positive")
	}
	u, err := url.Parse(cfg.ASRURL)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("TELESRV_ASR_URL must be an absolute http(s) URL without userinfo")
	}
	return nil
}

func validateLoginEmailConfig(cfg Config) error {
	if cfg.LoginEmailRequireSetup && !cfg.LoginEmailEnable {
		return fmt.Errorf("TELESRV_LOGIN_EMAIL_REQUIRE_SETUP requires TELESRV_LOGIN_EMAIL_ENABLE=true")
	}
	if cfg.AuthCodeTTL <= 0 {
		return fmt.Errorf("TELESRV_AUTH_CODE_TTL must be positive")
	}
	if cfg.AuthCodeMaxAttempts <= 0 {
		return fmt.Errorf("TELESRV_AUTH_CODE_MAX_ATTEMPTS must be positive")
	}
	if cfg.PhoneCodeLength < 4 || cfg.PhoneCodeLength > 10 {
		return fmt.Errorf("TELESRV_PHONE_CODE_LENGTH must be between 4 and 10")
	}
	if cfg.LoginEmailCodeLength < 4 || cfg.LoginEmailCodeLength > 10 {
		return fmt.Errorf("TELESRV_LOGIN_EMAIL_CODE_LENGTH must be between 4 and 10")
	}
	switch cfg.SMTPTLSMode {
	case "", "starttls", "tls", "none":
	default:
		return fmt.Errorf("TELESRV_SMTP_TLS must be starttls, tls, or none")
	}
	switch cfg.PhoneCodeDeliveryProvider {
	case "development", "webhook":
	default:
		return fmt.Errorf("TELESRV_PHONE_CODE_DELIVERY_PROVIDER must be development or webhook")
	}
	switch cfg.EmailCodeDeliveryProvider {
	case "smtp", "webhook":
	default:
		return fmt.Errorf("TELESRV_EMAIL_CODE_DELIVERY_PROVIDER must be smtp or webhook")
	}
	webhookEnabled := cfg.PhoneCodeDeliveryProvider == "webhook" ||
		(cfg.LoginEmailEnable && cfg.EmailCodeDeliveryProvider == "webhook")
	if webhookEnabled {
		if cfg.OTPWebhookTimeout <= 0 {
			return fmt.Errorf("TELESRV_OTP_WEBHOOK_TIMEOUT must be positive")
		}
		u, err := url.Parse(strings.TrimSpace(cfg.OTPWebhookURL))
		if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return fmt.Errorf("TELESRV_OTP_WEBHOOK_URL must be an absolute http(s) URL without userinfo")
		}
	}
	if !cfg.LoginEmailEnable || cfg.EmailCodeDeliveryProvider == "webhook" {
		return nil
	}
	if strings.TrimSpace(cfg.SMTPHost) == "" {
		return fmt.Errorf("TELESRV_SMTP_HOST is required when TELESRV_LOGIN_EMAIL_ENABLE=true")
	}
	if cfg.SMTPPort <= 0 || cfg.SMTPPort > 65535 {
		return fmt.Errorf("TELESRV_SMTP_PORT must be between 1 and 65535")
	}
	if strings.TrimSpace(cfg.SMTPFrom) == "" && strings.TrimSpace(cfg.SMTPUsername) == "" {
		return fmt.Errorf("TELESRV_SMTP_FROM or TELESRV_SMTP_USERNAME is required when TELESRV_LOGIN_EMAIL_ENABLE=true")
	}
	if cfg.SMTPTimeout <= 0 {
		return fmt.Errorf("TELESRV_SMTP_TIMEOUT must be positive")
	}
	return nil
}

func loadAIProviders(env envSource) []AIProviderConfig {
	names := env.envListOr("TELESRV_AI_PROVIDERS", []string{"local"})
	out := make([]AIProviderConfig, 0, len(names))
	for _, name := range names {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			continue
		}
		suffix := providerEnvSuffix(name)
		kind := env.envOr("TELESRV_AI_"+suffix+"_KIND", defaultAIProviderKind(name))
		out = append(out, AIProviderConfig{
			Name:            name,
			Kind:            strings.ToLower(strings.TrimSpace(kind)),
			BaseURL:         env.envOr("TELESRV_AI_"+suffix+"_BASE_URL", ""),
			APIKey:          env.envOr("TELESRV_AI_"+suffix+"_API_KEY", defaultAIProviderAPIKey(env, name)),
			Model:           env.envOr("TELESRV_AI_"+suffix+"_MODEL", ""),
			MaxOutputTokens: env.envIntOr("TELESRV_AI_"+suffix+"_MAX_OUTPUT_TOKENS", 1024),
			Temperature:     env.envFloatOr("TELESRV_AI_"+suffix+"_TEMPERATURE", 0.2),
			OmitTemperature: env.envBoolOr("TELESRV_AI_"+suffix+"_OMIT_TEMPERATURE", false),
			Thinking:        strings.ToLower(strings.TrimSpace(env.envOr("TELESRV_AI_"+suffix+"_THINKING", ""))),
		})
	}
	if len(out) == 0 {
		out = append(out, AIProviderConfig{Name: "local", Kind: "local", MaxOutputTokens: 1024, Temperature: 0.2})
	}
	return out
}

func providerEnvSuffix(name string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(name) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return strings.Trim(b.String(), "_")
}

func defaultAIProviderKind(name string) string {
	switch name {
	case "openai":
		return "openai_responses"
	case "openai_chat", "openai-compatible", "openai_compat":
		return "openai_chat"
	case "gemini":
		return "gemini"
	case "anthropic":
		return "anthropic"
	default:
		return name
	}
}

func defaultAIProviderAPIKey(env envSource, name string) string {
	switch name {
	case "openai", "openai_chat", "openai-compatible", "openai_compat":
		return env.envOr("OPENAI_API_KEY", "")
	case "gemini":
		return env.envOr("GEMINI_API_KEY", "")
	case "anthropic":
		return env.envOr("ANTHROPIC_API_KEY", "")
	default:
		return ""
	}
}

type envSource map[string]string

func loadConfigEnv() (envSource, error) {
	return loadConfigEnvMode(os.Getenv("TELESRV_CONFIG_MODE"))
}

// loadConfigEnvMode loads the .env file unless the configuration mode is
// production (CFG: in production `.env` MUST be ignored, secrets come from
// Vault delivery). The mode is read from the process environment only, because
// it decides whether `.env` is consulted at all.
func loadConfigEnvMode(mode string) (envSource, error) {
	if strings.TrimSpace(mode) == ConfigModeProduction {
		return nil, nil
	}
	path, explicit := configFilePath()
	if path == "" {
		return nil, nil
	}
	env, err := readEnvFile(path)
	if err != nil {
		if !explicit && os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("config file %q: %w", path, err)
	}
	return env, nil
}

// configFilePath resolves the config file path: TELESRV_CONFIG if explicitly given, otherwise the default .env;
// the return value also reports whether the path was explicit (a missing explicit path is a hard error, while a
// missing default falls back to the pure process environment). Empty after TrimSpace means the caller should skip
// reading the file. EnvDrift uses the same rule to locate the compared file, avoiding inconsistent behavior in
// the two places.
func configFilePath() (path string, explicit bool) {
	path, explicit = os.LookupEnv("TELESRV_CONFIG")
	if !explicit {
		path = defaultConfigFile
	}
	return strings.TrimSpace(path), explicit
}

func readEnvFile(path string) (envSource, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	values := make(envSource)
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for lineNo := 1; scanner.Scan(); lineNo++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("line %d: expected KEY=VALUE", lineNo)
		}
		key = strings.TrimSpace(key)
		if !strings.HasPrefix(key, "TELESRV_") || !validEnvKey(key) {
			return nil, fmt.Errorf("line %d: unsupported key %q; use TELESRV_* keys", lineNo, key)
		}
		value = strings.TrimSpace(value)
		if unquoted, ok := unquoteEnvValue(value); ok {
			value = unquoted
		}
		values[key] = value
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return values, nil
}

func validEnvKey(key string) bool {
	if key == "" {
		return false
	}
	for i, r := range key {
		if r == '_' || ('A' <= r && r <= 'Z') || (i > 0 && '0' <= r && r <= '9') {
			continue
		}
		return false
	}
	return true
}

func unquoteEnvValue(value string) (string, bool) {
	if len(value) < 2 {
		return "", false
	}
	quote := value[0]
	if quote != '"' && quote != '\'' {
		return "", false
	}
	if value[len(value)-1] != quote {
		return "", false
	}
	if quote == '\'' {
		return value[1 : len(value)-1], true
	}
	unquoted, err := strconv.Unquote(value)
	if err != nil {
		return value[1 : len(value)-1], true
	}
	return unquoted, true
}

func (e envSource) envBoolOr(key string, def bool) bool {
	if v := e.envOr(key, ""); v != "" {
		switch v {
		case "1", "true", "TRUE", "True", "yes", "on":
			return true
		case "0", "false", "FALSE", "False", "no", "off":
			return false
		}
	}
	return def
}

func (e envSource) envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	if v, ok := persistentOverride(key); ok && v != "" {
		return v
	}
	if v := e[key]; v != "" {
		return v
	}
	return def
}

// envAllowEmptyOr is for nullable settings where an explicitly empty process
// environment value must override a non-empty config-file value or default.
func (e envSource) envAllowEmptyOr(key, def string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	if v, ok := persistentOverride(key); ok {
		return v
	}
	if v, ok := e[key]; ok {
		return v
	}
	return def
}

func postgresDSN(e envSource) string {
	if dsn := e.envOr("TELESRV_POSTGRES_DSN", ""); dsn != "" {
		return dsn
	}
	// Match Compose's ${TELESRV_POSTGRES_PASSWORD:-telesrv}: an explicitly
	// empty process value overrides the file, then selects the local default.
	password := e.envAllowEmptyOr("TELESRV_POSTGRES_PASSWORD", "")
	if password == "" {
		password = "telesrv"
	}
	u := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword("telesrv", password),
		Host:   "127.0.0.1:5432",
		Path:   "/telesrv_main",
	}
	query := u.Query()
	query.Set("sslmode", "disable")
	u.RawQuery = query.Encode()
	return u.String()
}

func (e envSource) envListOr(key string, def []string) []string {
	v := e.envOr(key, "")
	if v == "" {
		return append([]string(nil), def...)
	}
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	if len(out) == 0 {
		return append([]string(nil), def...)
	}
	return out
}

func (e envSource) envIntOr(key string, def int) int {
	if v := e.envOr(key, ""); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func validateStrictMTProtoCapacityEnv(e envSource) error {
	for _, key := range []string{
		"TELESRV_MTPROTO_MAX_CONNECTIONS",
		"TELESRV_MTPROTO_MAX_CONNECTIONS_PER_IP",
		"TELESRV_MTPROTO_MAX_CONCURRENT_HANDSHAKES",
		"TELESRV_MTPROTO_RPC_MAX_INFLIGHT",
		"TELESRV_MTPROTO_RPC_QUEUE_SIZE",
		"TELESRV_MTPROTO_RPC_GLOBAL_WORKERS",
		"TELESRV_MTPROTO_RPC_GLOBAL_MAX_TASKS",
		"TELESRV_MTPROTO_RPC_DELIVERY_HOOK_WORKERS",
		"TELESRV_MTPROTO_RPC_DELIVERY_HOOK_MAX_PENDING",
		"TELESRV_MTPROTO_RPC_EXECUTION_MAX_ENTRIES",
		"TELESRV_MTPROTO_RPC_EXECUTION_AUTH_MAX_ENTRIES",
		"TELESRV_MTPROTO_RPC_EXECUTION_SESSION_MAX_ENTRIES",
		"TELESRV_MTPROTO_RPC_EXECUTION_PENDING_PER_AUTH",
		"TELESRV_MTPROTO_OUTBOUND_QUEUE_SIZE",
		"TELESRV_MTPROTO_OUTBOUND_CONTROL_QUEUE_SIZE",
		"TELESRV_CONTACT_REVERSE_BATCH_MAX_PAIRS",
		"TELESRV_CONTACT_REVERSE_BATCH_QUEUE",
		"TELESRV_CONTACT_SNAPSHOT_CACHE_MAX_VIEWERS",
		"TELESRV_PROFILE_PHOTO_CACHE_MAX",
	} {
		if raw := e.envOr(key, ""); raw != "" {
			if _, err := strconv.Atoi(raw); err != nil {
				return fmt.Errorf("%s must be a base-10 integer: %w", key, err)
			}
		}
	}
	for _, key := range []string{
		"TELESRV_MTPROTO_RPC_GLOBAL_MAX_BYTES",
		"TELESRV_MTPROTO_INBOUND_FRAME_GLOBAL_MAX_BYTES",
		"TELESRV_MTPROTO_OUTBOUND_TRACKED_GLOBAL_MAX_BYTES",
		"TELESRV_MTPROTO_OUTBOUND_CRITICAL_GLOBAL_MAX_BYTES",
		"TELESRV_MTPROTO_OUTBOUND_WRITE_GLOBAL_MAX_BYTES",
	} {
		if raw := e.envOr(key, ""); raw != "" {
			if _, err := strconv.ParseInt(raw, 10, 64); err != nil {
				return fmt.Errorf("%s must be a base-10 int64: %w", key, err)
			}
		}
	}
	return nil
}

func (e envSource) envInt64Or(key string, def int64) int64 {
	if v := e.envOr(key, ""); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		}
	}
	return def
}

func parsePositiveInt64List(values []string) ([]int64, error) {
	if len(values) == 0 {
		return nil, nil
	}
	out := make([]int64, 0, len(values))
	seen := make(map[int64]struct{}, len(values))
	for _, value := range values {
		id, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err != nil || id <= 0 {
			if err == nil {
				err = fmt.Errorf("must be positive")
			}
			return nil, fmt.Errorf("%q: %w", value, err)
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

func (e envSource) envFloatOr(key string, def float64) float64 {
	if v := e.envOr(key, ""); v != "" {
		if n, err := strconv.ParseFloat(v, 64); err == nil {
			return n
		}
	}
	return def
}

// envDurationOr reads a duration setting in time.ParseDuration format (e.g. "200ms", "30s"); falls back to the default on parse failure.
func (e envSource) envDurationOr(key string, def time.Duration) time.Duration {
	if v := e.envOr(key, ""); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}
