// Package web serves telesrv's read-only public link landing pages.
package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.uber.org/zap"

	"telesrv/internal/branding"
	"telesrv/internal/domain"
	"telesrv/internal/links"
	"telesrv/internal/seed/catalog"
)

type Config struct {
	Addr          string
	PublicBaseURL string
	AppScheme     string
	AppLinkBase   string
	WebBaseURL    string
	AppName       string
	// DefaultLanguage is the fallback for the public pages when the visitor's
	// Accept-Language names no supported language. Empty means "en".
	DefaultLanguage string
	// CustomTemplatesDir, when set, points at a directory whose templates/
	// subdirectory may override the embedded public pages file-by-file. An
	// override that fails to parse or execute falls back to the embedded default.
	CustomTemplatesDir string
	StickerSets        StickerSetResolver
	Users              UsernameResolver
	Channels           PublicChannelResolver
	Privacy            AnonymousPrivacyResolver
	Photos             ProfilePhotoResolver
	UniqueGifts        UniqueStarGiftResolver
	GiftWithdrawals    StarGiftWithdrawalResolver
	RevenueWithdrawals ChannelRevenueWithdrawalResolver
	ContactTokens      ContactTokenResolver
	CustomFragment     CustomFragmentHandler
	GiftClaim          http.Handler
	GiftClaimTest      http.Handler
	// TonConnectBridge is the dapp-facing TON Connect relay (enqueue requests,
	// poll the wallet's answers). Nil leaves the bridge unmounted.
	TonConnectBridge http.Handler
	// WalletStream is the SSE wallet transaction/account-state stream. Nil leaves
	// it unmounted.
	WalletStream http.Handler
	MiniApps     http.Handler
	// Serverless is the optional Telegram Serverless (tgcloud) management API.
	// Nil leaves it unmounted.
	Serverless http.Handler
	// ServerlessBasePath is the URL path prefix Serverless is mounted under; it
	// must match the CLI's TG_CLOUD_API_URL suffix. Empty means "/serverless".
	ServerlessBasePath string
	// ServerlessStatic serves hosted Mini App sites under ServerlessSitePath.
	ServerlessStatic http.Handler
	// ServerlessSitePath is the URL path prefix for hosted Mini App sites; empty
	// means "/app".
	ServerlessSitePath string
	ModerationAppeals  ModerationAppealResolver
	// AllowDevPayments registers the local dev/fiat Stars/Premium checkout
	// (/payments/dev-stars). Denied by default; enable only in dev/test. The
	// companion RPC gate (rpc.Config.AllowDevPayments) must be enabled too.
	AllowDevPayments bool
	// Payments registers the hosted external-provider checkout page, its status
	// endpoint, and the signed provider callbacks. Nil keeps them unmounted.
	Payments PaymentProviderHandler
	// TelegramLogin is the optional OIDC/Login HTTP adapter. Public Web owns
	// the listener so discovery/auth/token and public links share the exact
	// externally registered origin behind one reverse proxy.
	TelegramLogin http.Handler
}

type StickerSetResolver interface {
	ResolveStickerSet(ctx context.Context, ref domain.StickerSetRef) (domain.StickerSet, []domain.Document, bool, error)
}

type UsernameResolver interface {
	ByUsername(ctx context.Context, username string) (domain.User, bool, error)
}

// PublicChannelResolver exposes only the viewer-independent public username
// projection. viewerUserID is always zero for this anonymous Web endpoint.
type PublicChannelResolver interface {
	ResolvePublicChannelUsername(ctx context.Context, viewerUserID int64, username string) (domain.Channel, bool, error)
}

type AnonymousPrivacyResolver interface {
	CanSeeAnonymous(ctx context.Context, ownerUserID int64, key domain.PrivacyKey) (bool, error)
}

type ProfilePhotoResolver interface {
	CurrentProfilePhotoKind(ctx context.Context, ownerType domain.PeerType, ownerID int64, kind domain.ProfilePhotoKind) (domain.Photo, bool, error)
	GetPhoto(ctx context.Context, id int64) (domain.Photo, bool, error)
	GetFile(ctx context.Context, req domain.FileDownloadRequest) (domain.FileChunk, bool, error)
}

type UniqueStarGiftResolver interface {
	UniqueBySlug(ctx context.Context, slug string) (domain.UniqueStarGift, bool, error)
}

type StarGiftWithdrawalResolver interface {
	ResolveWithdrawal(ctx context.Context, providerRequestID string) (domain.StarGiftWithdrawal, bool, error)
	CompleteWithdrawal(ctx context.Context, providerRequestID string, date int) (domain.StarGiftWithdrawal, error)
}

type CustomFragmentHandler interface {
	http.Handler
	ServeWithdrawalPage(w http.ResponseWriter, r *http.Request, requestID string)
}

type ChannelRevenueWithdrawalResolver interface {
	ResolveRevenueWithdrawal(ctx context.Context, token string) (domain.ChannelRevenueWithdrawal, bool, error)
	CompleteRevenueWithdrawal(ctx context.Context, token string, date int) (domain.ChannelRevenueWithdrawal, error)
}

// ContactTokenResolver verifies a contacts.exportContactToken URL token and
// returns the target user ID for a public contact landing page.
type ContactTokenResolver interface {
	ResolveContactToken(ctx context.Context, token string) (int64, bool, error)
}

type ModerationAppealResolver interface {
	ResolveAppealLink(ctx context.Context, token string, now time.Time) (domain.ModerationAppealLink, bool, error)
	Appeal(ctx context.Context, appealID int64) (domain.ModerationAppeal, bool, error)
	SubmitAppealLink(ctx context.Context, token, text string, now time.Time) (domain.ModerationAppeal, bool, error)
}

func Start(ctx context.Context, cfg Config, logger *zap.Logger) (*http.Server, error) {
	addr := strings.TrimSpace(cfg.Addr)
	if addr == "" {
		return nil, nil
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	handler, err := newHandler(cfg, logger)
	if err != nil {
		return nil, err
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	go func() {
		logger.Info("Public link Web endpoint enabled",
			zap.String("addr", addr),
			zap.String("public_base_url", cfg.PublicBaseURL),
			zap.String("app_scheme", cfg.AppScheme),
			zap.String("app_link_base", cfg.AppLinkBase),
			zap.String("web_base_url", cfg.WebBaseURL))
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Warn("Public link Web endpoint exited", zap.Error(err))
		}
	}()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	return srv, nil
}

func NewHandler(cfg Config) (http.Handler, error) {
	return newHandler(cfg, zap.NewNop())
}

func newHandler(cfg Config, logger *zap.Logger) (http.Handler, error) {
	var err error
	if cfg.StickerSets == nil {
		return nil, fmt.Errorf("public Web sticker set resolver is nil")
	}
	if strings.TrimSpace(cfg.WebBaseURL) == "" {
		cfg.WebBaseURL = links.DefaultWebBaseURL
	}
	if strings.TrimSpace(cfg.AppName) == "" {
		cfg.AppName = branding.ProductName()
	}
	if cfg.PublicBaseURL, err = links.ValidateBaseURL(cfg.PublicBaseURL); err != nil {
		return nil, fmt.Errorf("public base URL: %w", err)
	}
	publicRoutePrefix, err := publicBaseRoutePrefix(cfg.PublicBaseURL)
	if err != nil {
		return nil, fmt.Errorf("public base URL route prefix: %w", err)
	}
	appLinks, err := links.NewAppLinkBuilder(cfg.AppScheme, cfg.AppLinkBase)
	if err != nil {
		return nil, fmt.Errorf("app links: %w", err)
	}
	if cfg.WebBaseURL, err = links.ValidateBaseURL(cfg.WebBaseURL); err != nil {
		return nil, fmt.Errorf("Web base URL: %w", err)
	}
	if cfg.AppName, err = links.ValidateAppName(cfg.AppName); err != nil {
		return nil, fmt.Errorf("app name: %w", err)
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	h := &handler{
		stickerSets:        cfg.StickerSets,
		users:              cfg.Users,
		channels:           cfg.Channels,
		privacy:            cfg.Privacy,
		photos:             cfg.Photos,
		uniqueGifts:        cfg.UniqueGifts,
		giftWithdrawals:    cfg.GiftWithdrawals,
		revenueWithdrawals: cfg.RevenueWithdrawals,
		customFragment:     cfg.CustomFragment,
		appeals:            cfg.ModerationAppeals,
		publicBaseURL:      cfg.PublicBaseURL,
		appLinks:           appLinks,
		contactTokens:      cfg.ContactTokens,
		webBaseURL:         cfg.WebBaseURL,
		appName:            cfg.AppName,
		defaultLanguage:    normalizeLanguage(cfg.DefaultLanguage),
		allowDevPayments:   cfg.AllowDevPayments,
		payments:           cfg.Payments,
		logger:             logger,
	}
	templates, err := loadTemplateSet(cfg.CustomTemplatesDir, logger)
	if err != nil {
		return nil, err
	}
	h.templates = templates
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", h.healthz)
	if cfg.AllowDevPayments {
		mux.HandleFunc("GET /payments/dev-stars", h.devStarsCheckout)
	}
	if cfg.Payments != nil && len(cfg.Payments.ProviderIDs()) > 0 {
		mux.HandleFunc("GET /payments/checkout", h.paymentCheckout)
		mux.HandleFunc("GET /payments/status", h.paymentStatus)
		mux.HandleFunc("POST /payments/webhook/{provider}", h.paymentWebhook)
	}
	mux.HandleFunc("GET /_public/avatar/{username}/{photoID}", h.publicAvatar)
	mux.HandleFunc("GET /addstickers/{shortName}", h.addStickers)
	mux.HandleFunc("GET /addemoji/{shortName}", h.addEmoji)
	mux.HandleFunc("GET /addlist/{slug}", h.addList)
	mux.HandleFunc("GET /joinchat/{hash}", h.joinChatLink)
	mux.HandleFunc("GET /contact/{token}", h.contactToken)
	mux.HandleFunc("GET /no-paid-messages/{token}", h.noPaidMessagesToken)
	mux.HandleFunc("GET /emoji/{file}", h.emojiKeywords)
	mux.HandleFunc("GET /nft/{slug}", h.uniqueGift)
	mux.HandleFunc("GET /nft/{slug}/{$}", h.uniqueGift)
	registerBearerCapabilityRoute(mux, "GET", publicRoutePrefix+"/gift-withdrawal/{requestID}", h.starGiftWithdrawal)
	registerBearerCapabilityRoute(mux, "POST", publicRoutePrefix+"/gift-withdrawal/{requestID}", h.completeStarGiftWithdrawal)
	registerBearerCapabilityRoute(mux, "GET", publicRoutePrefix+"/revenue-withdrawal/{requestID}", h.channelRevenueWithdrawal)
	registerBearerCapabilityRoute(mux, "POST", publicRoutePrefix+"/revenue-withdrawal/{requestID}", h.completeChannelRevenueWithdrawal)
	if cfg.CustomFragment != nil {
		mux.Handle("GET /custom-fragment", cfg.CustomFragment)
		mux.Handle("GET /custom-fragment/{$}", cfg.CustomFragment)
		mux.Handle("GET /custom-fragment/tonconnect-manifest.json", cfg.CustomFragment)
		mux.Handle("GET /custom-fragment/collection.json", cfg.CustomFragment)
		mux.Handle("GET /custom-fragment/icon.svg", cfg.CustomFragment)
		mux.Handle("GET /custom-fragment/metadata/gift/{slug}", cfg.CustomFragment)
		mux.Handle("GET /custom-fragment/media/gift/{slug}", cfg.CustomFragment)
		mux.Handle("POST /custom-fragment/api/gifts/{requestID}/{action}", cfg.CustomFragment)
	}
	if cfg.GiftClaim != nil {
		mux.Handle("GET /claim", cfg.GiftClaim)
		mux.Handle("GET /claim/{$}", cfg.GiftClaim)
		mux.Handle("GET /claim/tonconnect-manifest.json", cfg.GiftClaim)
		mux.Handle("GET /claim/icon.svg", cfg.GiftClaim)
		mux.Handle("GET /claim/admin", cfg.GiftClaim)
		mux.Handle("POST /claim/api/challenge", cfg.GiftClaim)
		mux.Handle("POST /claim/api/verify", cfg.GiftClaim)
		mux.Handle("POST /claim/api/mint", cfg.GiftClaim)
		mux.Handle("POST /claim/api/confirm", cfg.GiftClaim)
		mux.Handle("POST /claim/api/admin/status", cfg.GiftClaim)
		mux.Handle("POST /claim/api/admin/export", cfg.GiftClaim)
		mux.Handle("POST /claim/api/wallet/send", cfg.GiftClaim)
		mux.Handle("POST /claim/api/wallet/release", cfg.GiftClaim)
		mux.Handle("POST /claim/api/wallet/password", cfg.GiftClaim)
		mux.Handle("POST /claim/api/wallet/withdraw", cfg.GiftClaim)
	}
	if cfg.GiftClaimTest != nil {
		mux.Handle("GET /claimtest", cfg.GiftClaimTest)
		mux.Handle("GET /claimtest/{$}", cfg.GiftClaimTest)
		mux.Handle("GET /claimtest/tonconnect-manifest.json", cfg.GiftClaimTest)
		mux.Handle("GET /claimtest/icon.svg", cfg.GiftClaimTest)
		mux.Handle("GET /claimtest/admin", cfg.GiftClaimTest)
		mux.Handle("POST /claimtest/api/challenge", cfg.GiftClaimTest)
		mux.Handle("POST /claimtest/api/verify", cfg.GiftClaimTest)
		mux.Handle("POST /claimtest/api/mint", cfg.GiftClaimTest)
		mux.Handle("POST /claimtest/api/confirm", cfg.GiftClaimTest)
		mux.Handle("POST /claimtest/api/admin/status", cfg.GiftClaimTest)
		mux.Handle("POST /claimtest/api/admin/export", cfg.GiftClaimTest)
		mux.Handle("POST /claimtest/api/wallet/send", cfg.GiftClaimTest)
		mux.Handle("POST /claimtest/api/wallet/release", cfg.GiftClaimTest)
		mux.Handle("POST /claimtest/api/wallet/password", cfg.GiftClaimTest)
		mux.Handle("POST /claimtest/api/wallet/withdraw", cfg.GiftClaimTest)
	}
	if cfg.TonConnectBridge != nil {
		mux.Handle("POST /tonconnect/bridge/message", cfg.TonConnectBridge)
		mux.Handle("GET /tonconnect/bridge/message", cfg.TonConnectBridge)
	}
	if cfg.WalletStream != nil {
		mux.Handle("POST /wallet/stream", cfg.WalletStream)
		mux.Handle("GET /wallet/stream", cfg.WalletStream)
	}
	if cfg.MiniApps != nil {
		mux.Handle("GET /botfather", cfg.MiniApps)
		mux.Handle("GET /botfather/{$}", cfg.MiniApps)
		mux.Handle("GET /stickers", cfg.MiniApps)
		mux.Handle("GET /stickers/{$}", cfg.MiniApps)
		mux.Handle("GET /api/miniapps/botfather/status", cfg.MiniApps)
		mux.Handle("POST /api/miniapps/botfather/validate", cfg.MiniApps)
		mux.Handle("GET /api/miniapps/botfather/bots", cfg.MiniApps)
		mux.Handle("POST /api/miniapps/botfather/bots", cfg.MiniApps)
		mux.Handle("GET /api/miniapps/stickers", cfg.MiniApps)
		mux.Handle("GET /api/miniapps/stickers/mine", cfg.MiniApps)
		mux.Handle("POST /api/miniapps/stickers", cfg.MiniApps)
		mux.Handle("GET /api/miniapps/stickers/{shortName}", cfg.MiniApps)
	}
	if cfg.ModerationAppeals != nil {
		mux.HandleFunc("GET /appeal/{token}", h.moderationAppeal)
		mux.HandleFunc("POST /appeal/{token}", h.moderationAppeal)
	}
	if cfg.TelegramLogin != nil {
		mux.Handle("GET /.well-known/openid-configuration", cfg.TelegramLogin)
		mux.Handle("GET /.well-known/jwks.json", cfg.TelegramLogin)
		mux.Handle("GET /auth", cfg.TelegramLogin)
		mux.Handle("GET /crossapp", cfg.TelegramLogin)
		mux.Handle("GET /inapp", cfg.TelegramLogin)
		mux.Handle("POST /auth/status", cfg.TelegramLogin)
		mux.Handle("POST /token", cfg.TelegramLogin)
		mux.Handle("GET /telegram-login.js", cfg.TelegramLogin)
		mux.Handle("GET /js/telegram-login.js", cfg.TelegramLogin)
		mux.Handle("GET /telegram-widget.js", cfg.TelegramLogin)
		mux.Handle("GET /js/telegram-widget.js", cfg.TelegramLogin)
		mux.Handle("POST /telegram-widget/resolve", cfg.TelegramLogin)
	}
	mux.HandleFunc("GET /{username}", h.usernameLink)
	mux.HandleFunc("GET /{username}/{$}", h.usernameLink)
	handler := publicSecurityHeaders(mux)
	if cfg.Serverless != nil {
		basePath := strings.TrimRight(strings.TrimSpace(cfg.ServerlessBasePath), "/")
		if basePath == "" {
			basePath = "/serverless"
		}
		// Intercept before the mux: a subtree mount would collide with the
		// "/{username}/{$}" wildcard, which net/http rejects as ambiguous.
		handler = serverlessPrefixHandler(basePath, cfg.Serverless, handler)
	}
	if cfg.ServerlessStatic != nil {
		siteBase := strings.TrimRight(strings.TrimSpace(cfg.ServerlessSitePath), "/")
		if siteBase == "" || !strings.HasPrefix(siteBase, "/") {
			siteBase = "/app"
		}
		handler = serverlessPrefixHandler(siteBase, cfg.ServerlessStatic, handler)
	}
	return handler, nil
}

// serverlessPrefixHandler serves the management API from basePath (and below),
// stripping the prefix, and delegates everything else to next. Without the
// serverless handler, the mounted subtree simply does not exist.
func serverlessPrefixHandler(basePath string, serverless http.Handler, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != basePath && !strings.HasPrefix(r.URL.Path, basePath+"/") {
			next.ServeHTTP(w, r)
			return
		}
		clone := r.Clone(r.Context())
		clone.URL.Path = strings.TrimPrefix(r.URL.Path, basePath)
		if clone.URL.Path == "" {
			clone.URL.Path = "/"
		}
		serverless.ServeHTTP(w, clone)
	})
}

// publicBaseRoutePrefix returns the escaped path used by net/http patterns.
// links.ValidateBaseURL has already rejected credentials, query and fragment;
// keeping the escaped path here makes the listener consume the exact path root
// used by provider-generated bearer URLs.
func publicBaseRoutePrefix(publicBaseURL string) (string, error) {
	parsed, err := url.Parse(publicBaseURL)
	if err != nil {
		return "", err
	}
	prefix := strings.TrimRight(parsed.EscapedPath(), "/")
	if prefix == "/" {
		return "", nil
	}
	if prefix != "" && !strings.HasPrefix(prefix, "/") {
		return "", fmt.Errorf("path must be absolute")
	}
	return prefix, nil
}

func registerBearerCapabilityRoute(mux *http.ServeMux, method, pattern string, handler http.HandlerFunc) {
	mux.Handle(method+" "+pattern, bearerCapabilitySecurityHeaders(handler))
}

func bearerCapabilitySecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

type handler struct {
	stickerSets        StickerSetResolver
	users              UsernameResolver
	channels           PublicChannelResolver
	privacy            AnonymousPrivacyResolver
	photos             ProfilePhotoResolver
	uniqueGifts        UniqueStarGiftResolver
	giftWithdrawals    StarGiftWithdrawalResolver
	revenueWithdrawals ChannelRevenueWithdrawalResolver
	customFragment     CustomFragmentHandler
	appeals            ModerationAppealResolver
	publicBaseURL      string
	appLinks           links.AppLinkBuilder
	contactTokens      ContactTokenResolver
	webBaseURL         string
	appName            string
	defaultLanguage    string
	allowDevPayments   bool
	payments           PaymentProviderHandler
	templates          *templateSet
	logger             *zap.Logger
}

// translatorFor resolves the visitor's language for one request.
func (h *handler) translatorFor(r *http.Request) Translator {
	return newTranslator(resolveLanguage(r.Header.Get("Accept-Language"), h.defaultLanguage))
}

type moderationAppealPage struct {
	AppName      string
	CaseID       int64
	ExpiresAt    string
	Submitted    bool
	AppealID     int64
	AppealStatus domain.ModerationAppealStatus
	Error        string
	AppealText   string
	CanSubmit    bool
}

type devStarsCheckoutPage struct {
	AppName string
	FormID  string
}

func (h *handler) devStarsCheckout(w http.ResponseWriter, r *http.Request) {
	if !h.allowDevPayments {
		http.NotFound(w, r)
		return
	}
	raw := strings.TrimSpace(r.URL.Query().Get("form_id"))
	formID, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || formID == 0 || raw != strconv.FormatInt(formID, 10) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := h.templates.execute(w, "dev-stars-checkout", devStarsCheckoutPage{AppName: h.appName, FormID: raw}); err != nil {
		h.logger.Warn("render dev Stars checkout failed", zap.Error(err))
	}
}

func (h *handler) moderationAppeal(w http.ResponseWriter, r *http.Request) {
	if h.appeals == nil {
		http.NotFound(w, r)
		return
	}
	token := r.PathValue("token")
	now := time.Now().UTC()
	link, found, err := h.appeals.ResolveAppealLink(r.Context(), token, now)
	if err != nil || !found {
		http.NotFound(w, r)
		return
	}
	page := moderationAppealPage{
		AppName: h.appName, CaseID: link.CaseID,
		ExpiresAt: link.ExpiresAt.UTC().Format(time.RFC3339),
		Submitted: link.AppealID > 0, AppealID: link.AppealID,
		CanSubmit: link.AppealID == 0,
	}
	if link.AppealID > 0 {
		appeal, appealFound, appealErr := h.appeals.Appeal(r.Context(), link.AppealID)
		if appealErr != nil || !appealFound || appeal.CaseID != link.CaseID {
			h.logger.Warn("resolve linked moderation appeal status failed",
				zap.Int64("case_id", link.CaseID),
				zap.Int64("appeal_id", link.AppealID),
				zap.Error(appealErr))
			http.Error(w, "The appeal status is temporarily unavailable.", http.StatusServiceUnavailable)
			return
		}
		page.AppealStatus = appeal.Status
	}
	status := http.StatusOK
	if r.Method == http.MethodPost && !page.Submitted {
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		if err := r.ParseForm(); err != nil {
			page.Error = "The appeal form is too large or invalid."
			status = http.StatusBadRequest
		} else {
			page.AppealText = strings.TrimSpace(r.FormValue("appeal_text"))
			appeal, _, submitErr := h.appeals.SubmitAppealLink(
				r.Context(), token, page.AppealText, now,
			)
			switch {
			case submitErr == nil:
				page.Submitted = true
				page.CanSubmit = false
				page.AppealID = appeal.ID
				page.AppealStatus = appeal.Status
				page.AppealText = ""
			case errors.Is(submitErr, domain.ErrModerationCaseConflict):
				page.Error = "The moderation action is still being finalized. Please retry shortly."
				status = http.StatusConflict
			case errors.Is(submitErr, domain.ErrModerationCaseInvalid):
				page.Error = "The appeal text is invalid."
				status = http.StatusBadRequest
			default:
				h.logger.Warn("moderation appeal submission failed",
					zap.Int64("case_id", link.CaseID),
					zap.Error(submitErr))
				page.Error = "The appeal could not be submitted. Please retry."
				status = http.StatusInternalServerError
			}
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
	if err := h.templates.execute(w, "moderation-appeal", page); err != nil {
		h.logger.Warn("render moderation appeal page failed",
			zap.Int64("case_id", link.CaseID), zap.Error(err))
	}
}

type starGiftWithdrawalPage struct {
	AppName      string
	Title        string
	Slug         string
	Status       string
	OwnerAddress string
	GiftAddress  string
	ExpiresAt    string
	CanComplete  bool
}

func (h *handler) starGiftWithdrawal(w http.ResponseWriter, r *http.Request) {
	if h.customFragment != nil {
		h.customFragment.ServeWithdrawalPage(w, r, r.PathValue("requestID"))
		return
	}
	h.renderStarGiftWithdrawal(w, r, false)
}

func (h *handler) completeStarGiftWithdrawal(w http.ResponseWriter, r *http.Request) {
	if h.customFragment != nil {
		http.Error(w, "use the CustomFragment TON Connect flow", http.StatusMethodNotAllowed)
		return
	}
	h.renderStarGiftWithdrawal(w, r, true)
}

func (h *handler) renderStarGiftWithdrawal(w http.ResponseWriter, r *http.Request, complete bool) {
	requestID := strings.TrimSpace(r.PathValue("requestID"))
	if h.giftWithdrawals == nil || requestID == "" || len(requestID) > 256 {
		http.NotFound(w, r)
		return
	}
	var withdrawal domain.StarGiftWithdrawal
	var found bool
	var err error
	if complete {
		withdrawal, err = h.giftWithdrawals.CompleteWithdrawal(r.Context(), requestID, int(time.Now().Unix()))
		found = err == nil
	} else {
		withdrawal, found, err = h.giftWithdrawals.ResolveWithdrawal(r.Context(), requestID)
	}
	if err != nil || !found {
		http.NotFound(w, r)
		return
	}
	page := starGiftWithdrawalPage{AppName: h.appName, Title: withdrawal.Gift.Title, Slug: withdrawal.Gift.Slug,
		Status: withdrawal.Status, OwnerAddress: withdrawal.Gift.OwnerAddress, GiftAddress: withdrawal.Gift.GiftAddress,
		ExpiresAt:   time.Unix(int64(withdrawal.ExpiresAt), 0).UTC().Format(time.RFC3339),
		CanComplete: withdrawal.Status == "pending" && withdrawal.ExpiresAt > int(time.Now().Unix())}
	if page.Title == "" {
		page.Title = "Collectible gift export"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := h.templates.execute(w, "star-gift-withdrawal", page); err != nil {
		h.logger.Warn("render star gift withdrawal", zap.Error(err))
	}
}

type channelRevenueWithdrawalPage struct {
	AppName     string
	ChannelID   int64
	Amount      int64
	Unit        string
	Status      string
	ExpiresAt   string
	CanComplete bool
	Error       string
}

func (h *handler) channelRevenueWithdrawal(w http.ResponseWriter, r *http.Request) {
	h.renderChannelRevenueWithdrawal(w, r, false)
}

func (h *handler) completeChannelRevenueWithdrawal(w http.ResponseWriter, r *http.Request) {
	h.renderChannelRevenueWithdrawal(w, r, true)
}

func (h *handler) renderChannelRevenueWithdrawal(w http.ResponseWriter, r *http.Request, complete bool) {
	token := strings.TrimSpace(r.PathValue("requestID"))
	if h.revenueWithdrawals == nil || token == "" || len(token) > 256 {
		http.NotFound(w, r)
		return
	}
	now := int(time.Now().Unix())
	var (
		withdrawal domain.ChannelRevenueWithdrawal
		found      bool
		err        error
	)
	if complete {
		withdrawal, err = h.revenueWithdrawals.CompleteRevenueWithdrawal(r.Context(), token, now)
		found = err == nil
	} else {
		withdrawal, found, err = h.revenueWithdrawals.ResolveRevenueWithdrawal(r.Context(), token)
	}
	if !found && err == nil {
		http.NotFound(w, r)
		return
	}
	page := channelRevenueWithdrawalPage{AppName: h.appName, ChannelID: withdrawal.ChannelID,
		Amount: withdrawal.Amount, Unit: "Stars", Status: withdrawal.Status}
	if withdrawal.Currency == domain.ChannelRevenueTON {
		page.Unit = "nanoton"
	}
	status := http.StatusOK
	if err != nil {
		switch {
		case errors.Is(err, domain.ErrChannelRevenueWithdrawalExpired):
			page.Status, page.Error, status = "expired", "This claim link has expired.", http.StatusGone
		case errors.Is(err, domain.ErrChannelRevenueInsufficient):
			page.Status, page.Error, status = "pending", "The channel no longer has enough available revenue for this claim.", http.StatusConflict
		case errors.Is(err, domain.ErrChannelRevenueWithdrawalInvalid):
			http.NotFound(w, r)
			return
		default:
			h.logger.Warn("complete channel revenue withdrawal", zap.Error(err))
			page.Status, page.Error, status = "pending", "The claim could not be completed. Please retry.", http.StatusInternalServerError
		}
	}
	if withdrawal.ExpiresAt > 0 {
		page.ExpiresAt = time.Unix(int64(withdrawal.ExpiresAt), 0).UTC().Format(time.RFC3339)
	}
	if page.Status == "pending" && withdrawal.ExpiresAt <= now {
		page.Status = "expired"
	}
	page.CanComplete = err == nil && page.Status == "pending" && withdrawal.ExpiresAt > now
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if renderErr := h.templates.execute(w, "channel-revenue-withdrawal", page); renderErr != nil {
		h.logger.Warn("render channel revenue withdrawal", zap.Error(renderErr))
	}
}

func (h *handler) healthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("ok\n"))
}

func (h *handler) addStickers(w http.ResponseWriter, r *http.Request) {
	h.serveSet(w, r, "addstickers")
}

func (h *handler) addEmoji(w http.ResponseWriter, r *http.Request) {
	h.serveSet(w, r, "addemoji")
}

func (h *handler) addList(w http.ResponseWriter, r *http.Request) {
	slug := strings.TrimSpace(r.PathValue("slug"))
	if !validSlugPath(slug) {
		http.NotFound(w, r)
		return
	}
	app := h.appURL("addlist", "slug", slug)
	lang := h.translatorFor(r)
	data := pageData{
		AppName:      h.appName,
		Translator:   lang,
		Title:        "Shared Folder",
		KindLabel:    lang.Tr("kindSharedFolder"),
		Subtitle:     slug,
		Description:  lang.Tr("descSharedFolder"),
		CanonicalURL: h.publicURL("addlist", slug),
		AppURL:       template.URL(app),
		LegacyTgURL:  template.URL(legacyTgURL("addlist", "slug", slug)),
	}
	data.AppURLJS = template.JS(strconv.Quote(app))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=60")
	// The body depends on Accept-Language, and the page is publicly
	// cacheable, so a shared cache must key on it.
	w.Header().Add("Vary", "Accept-Language")
	if err := h.templates.execute(w, "landing", data); err != nil {
		http.Error(w, "render shared folder page failed", http.StatusInternalServerError)
	}
}

func (h *handler) joinChatLink(w http.ResponseWriter, r *http.Request) {
	h.inviteLink(w, r, strings.TrimSpace(r.PathValue("hash")))
}

// inviteLink renders a landing page for /+HASH and /joinchat/HASH that opens
// the invite in the app. It does not resolve the chat: the app shows the
// preview (messages.checkChatInvite) once it opens the link.
func (h *handler) inviteLink(w http.ResponseWriter, r *http.Request, hash string) {
	if !links.ValidInviteHash(hash) {
		h.serveUsernameNotFound(w, r, "+"+hash)
		return
	}

	app := h.appLinks.BuildInvite(hash)
	lang := h.translatorFor(r)
	data := pageData{
		AppName:      h.appName,
		Translator:   lang,
		Title:        "Group Invite",
		KindLabel:    lang.Tr("kindInviteLink"),
		Subtitle:     "+" + hash,
		Description:  lang.Tr("descInviteLink"),
		CanonicalURL: h.publicBaseURL + "/+" + hash,
		AppURL:       template.URL(app),
		LegacyTgURL:  template.URL(legacyTgURL("join", "invite", hash)),
	}
	data.AppURLJS = template.JS(strconv.Quote(app))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=60")
	// The body depends on Accept-Language, and the page is publicly
	// cacheable, so a shared cache must key on it.
	w.Header().Add("Vary", "Accept-Language")
	if err := h.templates.execute(w, "landing", data); err != nil {
		http.Error(w, "render invite page failed", http.StatusInternalServerError)
	}
}

func (h *handler) contactToken(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.PathValue("token"))
	if h.contactTokens == nil || token == "" || len(token) > 512 {
		http.NotFound(w, r)
		return
	}
	userID, found, err := h.contactTokens.ResolveContactToken(r.Context(), token)
	if err != nil {
		h.logger.Warn("Public contact token resolution failed", zap.Error(err))
		http.Error(w, "contact link lookup failed", http.StatusInternalServerError)
		return
	}
	if !found || userID <= 0 {
		http.NotFound(w, r)
		return
	}
	appURL := h.appLinks.BuildUser(userID)
	legacyTg := "tg://user?id=" + strconv.FormatInt(userID, 10)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	appName := template.HTMLEscapeString(h.appName)
	_, _ = fmt.Fprintf(w, `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>%s Contact</title></head><body><h1>%s Contact</h1><p><a href="%s">Open contact in %s</a></p><p><a href="%s">Open with tg://</a></p></body></html>`,
		appName, appName, template.HTMLEscapeString(appURL), appName, template.HTMLEscapeString(legacyTg))
}

// emojiKeywords serves the seeded emoji keyword dictionary referenced by
// messages.getEmojiURL (`/emoji/<lang>.json`).
func (h *handler) emojiKeywords(w http.ResponseWriter, r *http.Request) {
	file := strings.TrimSpace(r.PathValue("file"))
	lang, ok := strings.CutSuffix(file, ".json")
	if !ok || lang == "" || len(lang) > 32 {
		http.NotFound(w, r)
		return
	}
	set, found := catalog.EmojiKeywords(lang)
	if !found {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_ = json.NewEncoder(w).Encode(set)
}

// noPaidMessagesToken renders a minimal landing page for exported
// contacts.exportNoPaidMessagesToken URLs so shared links do not 404. The token
// is displayed for the recipient to paste/import in the app; the page is
// uncached and never refers the token to third parties.
func (h *handler) noPaidMessagesToken(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.PathValue("token"))
	if token == "" || len(token) > domain.MaxNoPaidMessagesTokenLength || !utf8.ValidString(token) {
		http.NotFound(w, r)
		return
	}
	appName := template.HTMLEscapeString(h.appName)
	escapedToken := template.HTMLEscapeString(token)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	_, _ = fmt.Fprintf(w, `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>%s No-Paid-Messages Token</title></head><body><h1>%s No-Paid-Messages Token</h1><p>Open this link in %s or import the token below in the app.</p><p><code>%s</code></p></body></html>`,
		appName, appName, appName, escapedToken)
}

func (h *handler) uniqueGift(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if h.uniqueGifts == nil || !validStarGiftSlugPath(slug) {
		http.NotFound(w, r)
		return
	}
	unique, found, err := h.uniqueGifts.UniqueBySlug(r.Context(), slug)
	if err != nil {
		h.logger.Error("Public unique star gift lookup failed", zap.String("slug", slug), zap.Error(err))
		http.Error(w, "collectible gift lookup failed", http.StatusInternalServerError)
		return
	}
	if !found {
		http.NotFound(w, r)
		return
	}
	canonicalSlug := unique.Slug
	if unique.ID <= 0 || unique.GiftID <= 0 || unique.Num <= 0 ||
		!validStarGiftSlugPath(canonicalSlug) || !strings.EqualFold(slug, canonicalSlug) ||
		!utf8.ValidString(unique.Title) || utf8.RuneCountInString(unique.Title) > domain.MaxStarGiftTitleRunes {
		h.logger.Error("Public unique star gift resolver returned invalid aggregate",
			zap.String("requested_slug", slug), zap.String("resolved_slug", canonicalSlug),
			zap.Int64("unique_id", unique.ID), zap.Int64("gift_id", unique.GiftID), zap.Int("num", unique.Num))
		http.Error(w, "collectible gift lookup failed", http.StatusInternalServerError)
		return
	}
	if slug != canonicalSlug || strings.HasSuffix(r.URL.Path, "/") {
		http.Redirect(w, r, h.publicURL("nft", canonicalSlug), http.StatusPermanentRedirect)
		return
	}
	title := strings.TrimSpace(unique.Title)
	if title == "" {
		title = "Collectible gift"
	}
	subtitle := fmt.Sprintf("Collectible #%d", unique.Num)
	if unique.AvailabilityIssued > 0 && unique.AvailabilityTotal >= unique.AvailabilityIssued {
		subtitle += fmt.Sprintf(" · %s/%s issued", groupedDecimal(unique.AvailabilityIssued), groupedDecimal(unique.AvailabilityTotal))
	}
	app := h.appURL("nft", "slug", canonicalSlug)
	lang := h.translatorFor(r)
	data := pageData{
		AppName:      h.appName,
		Translator:   lang,
		Title:        title,
		KindLabel:    lang.Tr("kindGift"),
		Subtitle:     subtitle,
		Description:  lang.Tr("descGift", h.appName),
		CanonicalURL: h.publicURL("nft", canonicalSlug),
		AppURL:       template.URL(app),
		LegacyTgURL:  template.URL(legacyTgURL("nft", "slug", canonicalSlug)),
	}
	data.AppURLJS = template.JS(strconv.Quote(app))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=60, must-revalidate")
	// The body depends on Accept-Language, and the page is publicly
	// cacheable, so a shared cache must key on it.
	w.Header().Add("Vary", "Accept-Language")
	if err := h.templates.execute(w, "landing", data); err != nil {
		h.logger.Error("Render public unique star gift page failed", zap.String("slug", canonicalSlug), zap.Error(err))
	}
}

func (h *handler) usernameLink(w http.ResponseWriter, r *http.Request) {
	username := strings.TrimSpace(r.PathValue("username"))
	// /+HASH is an invite link (the t.me form), not a username.
	if hash, ok := strings.CutPrefix(username, "+"); ok {
		h.inviteLink(w, r, hash)
		return
	}
	if !validUsernamePath(username) {
		h.serveUsernameNotFound(w, r, username)
		return
	}
	params, ok := publicResolveQuery(r.URL.RawQuery)
	if !ok {
		http.Error(w, "public link query is too large or invalid", http.StatusRequestURITooLong)
		return
	}
	peer, found, err := h.resolvePublicPeer(r.Context(), username)
	if err != nil {
		h.logger.Error("Public username lookup failed", zap.String("username", username), zap.Error(err))
		http.Error(w, "username lookup failed", http.StatusInternalServerError)
		return
	}
	if !found {
		h.serveUsernameNotFound(w, r, username)
		return
	}
	app := h.appLinks.BuildUsername(peer.username, params)
	params.Set("domain", peer.username)
	legacy := schemeURLValues("tg", "resolve", params)
	lang := h.translatorFor(r)
	description := peer.about
	if description == "" {
		description = peer.fallbackDescription(lang, h.appName)
	}
	data := usernamePageData{
		AppName:      h.appName,
		Translator:   lang,
		AppInitial:   appInitial(h.appName),
		Title:        peer.title,
		Username:     peer.username,
		Verified:     peer.verified,
		Extra:        peer.extra(lang),
		Description:  description,
		CanonicalURL: h.publicUsernameURL(peer.username),
		HomeURL:      h.publicBaseURL + "/",
		AppURL:       template.URL(app),
		LegacyTgURL:  template.URL(legacy),
		WebURL:       template.URL(publicWebAppURL(h.webBaseURL, legacy)),
		ButtonLabel:  peer.buttonLabel(lang),
		Initials:     peer.initials(),
	}
	if peer.hasPhoto {
		data.PhotoURL = h.publicAvatarURL(peer.username, peer.photo.ID)
	}
	data.AppURLJS = template.JS(strconv.Quote(app))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=60, must-revalidate")
	// The body depends on Accept-Language, and the page is publicly
	// cacheable, so a shared cache must key on it.
	w.Header().Add("Vary", "Accept-Language")
	if err := h.templates.execute(w, "username-landing", data); err != nil {
		h.logger.Error("Render public username page failed", zap.String("username", peer.username), zap.Error(err))
	}
}

const maxPublicAvatarBytes = 4 << 20

func (h *handler) publicAvatar(w http.ResponseWriter, r *http.Request) {
	username := strings.TrimSpace(r.PathValue("username"))
	photoID, err := strconv.ParseInt(r.PathValue("photoID"), 10, 64)
	if err != nil || photoID <= 0 || !validUsernamePath(username) || h.photos == nil {
		http.NotFound(w, r)
		return
	}
	peer, found, err := h.resolvePublicPeer(r.Context(), username)
	if err != nil {
		h.logger.Error("Public avatar peer lookup failed", zap.String("username", username), zap.Error(err))
		http.Error(w, "avatar lookup failed", http.StatusInternalServerError)
		return
	}
	if !found || !peer.hasPhoto || peer.photo.ID != photoID {
		http.NotFound(w, r)
		return
	}
	size, inline, ok := bestPublicPhotoSize(peer.photo.Sizes)
	if !ok {
		http.NotFound(w, r)
		return
	}
	etag := fmt.Sprintf("\"public-avatar-%d-%s-%d\"", peer.photo.ID, size.Type, size.Size)
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "public, max-age=300, must-revalidate")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	data := inline
	mimeType := ""
	if len(data) == 0 {
		chunk, found, err := h.photos.GetFile(r.Context(), domain.FileDownloadRequest{
			LocationKey: fmt.Sprintf("photo:%d:%s", peer.photo.ID, size.Type),
			Limit:       maxPublicAvatarBytes + 1,
		})
		if err != nil {
			h.logger.Error("Read public avatar blob failed", zap.String("username", username), zap.Int64("photo_id", photoID), zap.Error(err))
			http.Error(w, "avatar read failed", http.StatusInternalServerError)
			return
		}
		if !found || chunk.Total <= 0 || chunk.Total > maxPublicAvatarBytes || int64(len(chunk.Bytes)) != chunk.Total {
			h.logger.Warn("Public avatar blob is missing or outside bounds", zap.String("username", username), zap.Int64("photo_id", photoID), zap.Int64("total", chunk.Total), zap.Int("bytes", len(chunk.Bytes)))
			http.NotFound(w, r)
			return
		}
		data = chunk.Bytes
		mimeType = chunk.MimeType
	}
	if len(data) == 0 || len(data) > maxPublicAvatarBytes {
		http.NotFound(w, r)
		return
	}
	detected := http.DetectContentType(data)
	if !safePublicImageType(detected) {
		h.logger.Warn("Public avatar blob is not a safe raster image", zap.String("username", username), zap.Int64("photo_id", photoID), zap.String("detected_type", detected), zap.String("stored_type", mimeType))
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", detected)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	if peer.photo.Date > 0 {
		w.Header().Set("Last-Modified", time.Unix(int64(peer.photo.Date), 0).UTC().Format(http.TimeFormat))
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (h *handler) serveSet(w http.ResponseWriter, r *http.Request, pathKind string) {
	shortName := strings.TrimSpace(r.PathValue("shortName"))
	if !validShortNamePath(shortName) {
		http.NotFound(w, r)
		return
	}
	set, docs, found, err := h.stickerSets.ResolveStickerSet(r.Context(), domain.StickerSetRef{
		Kind:      domain.StickerSetRefByShortName,
		ShortName: shortName,
	})
	if err != nil {
		http.Error(w, "sticker set lookup failed", http.StatusInternalServerError)
		return
	}
	if !found || set.Deleted {
		http.NotFound(w, r)
		return
	}
	canonicalKind := linkKind(set)
	if canonicalKind != pathKind {
		http.Redirect(w, r, h.publicURL(canonicalKind, set.ShortName), http.StatusPermanentRedirect)
		return
	}
	count := set.Count
	if count == 0 {
		count = len(docs)
	}
	app := h.appURL(canonicalKind, "set", set.ShortName)
	lang := h.translatorFor(r)
	data := pageData{
		AppName:      h.appName,
		Translator:   lang,
		Title:        fallbackTitle(set),
		KindLabel:    kindLabel(lang, set),
		Subtitle:     fmt.Sprintf("@%s · %d %s", set.ShortName, count, itemNoun(lang, set, count)),
		Description:  lang.Tr("descSet"),
		CanonicalURL: h.publicURL(canonicalKind, set.ShortName),
		AppURL:       template.URL(app),
		LegacyTgURL:  template.URL(legacyTgURL(canonicalKind, "set", set.ShortName)),
	}
	data.AppURLJS = template.JS(strconv.Quote(app))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=60")
	// The body depends on Accept-Language, and the page is publicly
	// cacheable, so a shared cache must key on it.
	w.Header().Add("Vary", "Accept-Language")
	if err := h.templates.execute(w, "landing", data); err != nil {
		http.Error(w, "render sticker set page failed", http.StatusInternalServerError)
	}
}

func (h *handler) publicURL(kind, value string) string {
	return h.publicBaseURL + "/" + kind + "/" + url.PathEscape(value)
}

func (h *handler) publicUsernameURL(username string) string {
	return h.publicBaseURL + "/" + url.PathEscape(username)
}

func (h *handler) publicAvatarURL(username string, photoID int64) string {
	return h.publicBaseURL + "/_public/avatar/" + url.PathEscape(username) + "/" + strconv.FormatInt(photoID, 10)
}

type publicPeerKind string

const (
	publicPeerUser       publicPeerKind = "user"
	publicPeerBot        publicPeerKind = "bot"
	publicPeerChannel    publicPeerKind = "channel"
	publicPeerSupergroup publicPeerKind = "supergroup"
)

type publicPeer struct {
	kind        publicPeerKind
	username    string
	title       string
	about       string
	verified    bool
	memberCount int
	photo       domain.Photo
	hasPhoto    bool
}

func (h *handler) resolvePublicPeer(ctx context.Context, username string) (publicPeer, bool, error) {
	var (
		u      domain.User
		userOK bool
		ch     domain.Channel
		chOK   bool
		err    error
	)
	if h.users != nil {
		u, userOK, err = h.users.ByUsername(ctx, username)
		if err != nil {
			return publicPeer{}, false, err
		}
	}
	if h.channels != nil {
		ch, chOK, err = h.channels.ResolvePublicChannelUsername(ctx, 0, username)
		if err != nil {
			return publicPeer{}, false, err
		}
	}
	if userOK && chOK {
		return publicPeer{}, false, fmt.Errorf("public username %q has multiple owners", username)
	}
	if userOK {
		return h.publicUserPeer(ctx, username, u)
	}
	if chOK {
		return h.publicChannelPeer(ctx, username, ch)
	}
	return publicPeer{}, false, nil
}

func (h *handler) publicUserPeer(ctx context.Context, requested string, u domain.User) (publicPeer, bool, error) {
	requested = domain.NormalizeUsername(requested)
	if u.ID == 0 || !validUsernamePath(requested) {
		return publicPeer{}, false, fmt.Errorf("user username lookup returned invalid owner for %q", requested)
	}
	canonicalUsername := requested
	if strings.EqualFold(strings.TrimSpace(u.Username), requested) && validUsernamePath(u.Username) {
		canonicalUsername = strings.TrimSpace(u.Username)
	}
	title := strings.TrimSpace(u.FirstName + " " + u.LastName)
	if title == "" {
		title = canonicalUsername
	}
	if err := validatePublicPeerText(title, u.About); err != nil {
		return publicPeer{}, false, fmt.Errorf("invalid public user %q: %w", requested, err)
	}
	about := strings.TrimSpace(u.About)
	photoKind := domain.ProfilePhotoKindProfile
	if !u.Bot && h.privacy != nil {
		visible, err := h.privacy.CanSeeAnonymous(ctx, u.ID, domain.PrivacyKeyAbout)
		if err != nil {
			return publicPeer{}, false, fmt.Errorf("evaluate public about privacy: %w", err)
		}
		if !visible {
			about = ""
		}
		visible, err = h.privacy.CanSeeAnonymous(ctx, u.ID, domain.PrivacyKeyProfilePhoto)
		if err != nil {
			return publicPeer{}, false, fmt.Errorf("evaluate public profile photo privacy: %w", err)
		}
		if !visible {
			photoKind = domain.ProfilePhotoKindFallback
		}
	}
	peer := publicPeer{
		kind:     publicPeerUser,
		username: canonicalUsername,
		title:    title,
		about:    about,
		verified: u.Verified,
	}
	if u.Bot {
		peer.kind = publicPeerBot
	}
	if h.photos != nil {
		photo, found, err := h.photos.CurrentProfilePhotoKind(ctx, domain.PeerTypeUser, u.ID, photoKind)
		if err != nil {
			return publicPeer{}, false, fmt.Errorf("load public user photo: %w", err)
		}
		if found && photo.ID != 0 {
			if _, _, renderable := bestPublicPhotoSize(photo.Sizes); renderable {
				peer.photo, peer.hasPhoto = photo, true
			}
		}
	}
	return peer, true, nil
}

func (h *handler) publicChannelPeer(ctx context.Context, requested string, ch domain.Channel) (publicPeer, bool, error) {
	requested = domain.NormalizeUsername(requested)
	if ch.ID == 0 || ch.Deleted || ch.ParticipantsCount < 0 || (!ch.Broadcast && !ch.Megagroup) || !validUsernamePath(requested) {
		return publicPeer{}, false, fmt.Errorf("channel username lookup returned invalid owner for %q", requested)
	}
	canonicalUsername := requested
	if strings.EqualFold(strings.TrimSpace(ch.Username), requested) && validUsernamePath(ch.Username) {
		canonicalUsername = strings.TrimSpace(ch.Username)
	}
	if err := validatePublicPeerText(ch.Title, ch.About); err != nil {
		return publicPeer{}, false, fmt.Errorf("invalid public channel %q: %w", requested, err)
	}
	peer := publicPeer{
		kind:        publicPeerChannel,
		username:    canonicalUsername,
		title:       strings.TrimSpace(ch.Title),
		about:       strings.TrimSpace(ch.About),
		verified:    ch.Verified,
		memberCount: ch.ParticipantsCount,
	}
	if ch.Megagroup {
		peer.kind = publicPeerSupergroup
	}
	if h.photos != nil && ch.PhotoID != 0 {
		photo, found, err := h.photos.GetPhoto(ctx, ch.PhotoID)
		if err != nil {
			return publicPeer{}, false, fmt.Errorf("load public channel photo: %w", err)
		}
		if !found {
			return publicPeer{}, false, fmt.Errorf("channel %q current photo %d is missing", ch.Username, ch.PhotoID)
		}
		if photo.ID == ch.PhotoID {
			if _, _, renderable := bestPublicPhotoSize(photo.Sizes); renderable {
				peer.photo, peer.hasPhoto = photo, true
			}
		} else {
			return publicPeer{}, false, fmt.Errorf("channel %q photo lookup returned id %d, want %d", ch.Username, photo.ID, ch.PhotoID)
		}
	}
	return peer, true, nil
}

func validatePublicPeerText(title, about string) error {
	if strings.TrimSpace(title) == "" || utf8.RuneCountInString(title) > 256 {
		return fmt.Errorf("title is empty or too long")
	}
	if utf8.RuneCountInString(about) > 4096 {
		return fmt.Errorf("about is too long")
	}
	return nil
}

func (p publicPeer) buttonLabel(lang Translator) string {
	switch p.kind {
	case publicPeerBot:
		return lang.Tr("startBot")
	case publicPeerChannel:
		return lang.Tr("viewChannel")
	case publicPeerSupergroup:
		return lang.Tr("viewGroup")
	default:
		return lang.Tr("sendMessage")
	}
}

func (p publicPeer) extra(lang Translator) string {
	switch p.kind {
	case publicPeerBot:
		return lang.Tr("extraBot")
	case publicPeerChannel:
		noun := lang.Tr("extraSubscribers")
		if p.memberCount == 1 {
			noun = lang.Tr("extraSubscriber")
		}
		return groupedDecimal(p.memberCount) + " " + noun
	case publicPeerSupergroup:
		noun := lang.Tr("extraMembers")
		if p.memberCount == 1 {
			noun = lang.Tr("extraMember")
		}
		return groupedDecimal(p.memberCount) + " " + noun
	default:
		return ""
	}
}

func (p publicPeer) fallbackDescription(lang Translator, appName string) string {
	switch p.kind {
	case publicPeerBot:
		return lang.Tr("descBotOpen", appName)
	case publicPeerChannel:
		return lang.Tr("descChannelOpen", appName)
	case publicPeerSupergroup:
		return lang.Tr("descSupergroupOpen", appName)
	default:
		return lang.Tr("descUserOpen", appName, p.username)
	}
}

func (p publicPeer) initials() string {
	words := strings.Fields(p.title)
	if len(words) == 0 {
		words = []string{p.username}
	}
	first := []rune(words[0])
	if len(first) == 0 {
		return "T"
	}
	out := []rune{first[0]}
	if len(words) > 1 {
		last := []rune(words[len(words)-1])
		if len(last) > 0 {
			out = append(out, last[0])
		}
	}
	return strings.ToUpper(string(out))
}

func groupedDecimal(n int) string {
	if n < 0 {
		n = 0
	}
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + " " + s[i:]
	}
	return s
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func appInitial(name string) string {
	for _, r := range name {
		return strings.ToUpper(string(r))
	}
	return "T"
}

const (
	maxPublicLinkRawQuery = 2048
	maxPublicLinkParams   = 16
	maxPublicLinkValues   = 2
	maxPublicLinkValueLen = 512
)

func publicResolveQuery(raw string) (url.Values, bool) {
	if len(raw) > maxPublicLinkRawQuery {
		return nil, false
	}
	values, err := url.ParseQuery(raw)
	if err != nil || len(values) > maxPublicLinkParams {
		return nil, false
	}
	out := make(url.Values, len(values)+1)
	for key, items := range values {
		if strings.EqualFold(key, "domain") {
			continue
		}
		if !validPublicQueryKey(key) || len(items) > maxPublicLinkValues {
			return nil, false
		}
		for _, value := range items {
			if len(value) > maxPublicLinkValueLen || !utf8.ValidString(value) {
				return nil, false
			}
			out.Add(key, value)
		}
	}
	return out, true
}

func validPublicQueryKey(key string) bool {
	if key == "" || len(key) > 32 {
		return false
	}
	for _, r := range key {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			continue
		}
		return false
	}
	return true
}

func bestPublicPhotoSize(sizes []domain.PhotoSize) (domain.PhotoSize, []byte, bool) {
	var (
		best      domain.PhotoSize
		bestBytes []byte
		bestScore int64 = -1
	)
	for _, size := range sizes {
		if !validPhotoSizeType(size.Type) {
			continue
		}
		var inline []byte
		switch size.Kind {
		case domain.PhotoSizeKindCached:
			if len(size.Bytes) == 0 || len(size.Bytes) > maxPublicAvatarBytes {
				continue
			}
			inline = size.Bytes
		case domain.PhotoSizeKindDefault, domain.PhotoSizeKindProgressive:
			// Downloadable static raster size.
		default:
			continue
		}
		score := int64(size.W) * int64(size.H)
		if score <= 0 {
			score = int64(size.Size)
		}
		if score > bestScore {
			best, bestBytes, bestScore = size, inline, score
		}
	}
	return best, bestBytes, bestScore >= 0
}

func validPhotoSizeType(value string) bool {
	if value == "" || len(value) > 8 {
		return false
	}
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			continue
		}
		return false
	}
	return true
}

func safePublicImageType(value string) bool {
	switch value {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return true
	default:
		return false
	}
}

func schemeURLValues(scheme, kind string, values url.Values) string {
	return (&url.URL{Scheme: scheme, Host: kind, RawQuery: values.Encode()}).String()
}

func publicWebAppURL(webBaseURL, legacyURL string) string {
	return strings.TrimRight(webBaseURL, "/") + "/#?tgaddr=" + url.QueryEscape(legacyURL)
}

func publicSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		miniAppPath := strings.HasPrefix(r.URL.Path, "/botfather") || strings.HasPrefix(r.URL.Path, "/stickers") || strings.HasPrefix(r.URL.Path, "/api/miniapps/")
		if miniAppPath {
			// These pages are intentionally self-contained: no Telegram or CDN
			// origin is allowed to become an accidental dependency.
			w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self' data:; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		} else if strings.HasPrefix(r.URL.Path, "/custom-fragment") || strings.HasPrefix(r.URL.Path, "/gift-withdrawal/") || strings.HasPrefix(r.URL.Path, "/claim") {
			w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self' data: https:; style-src 'unsafe-inline'; script-src 'unsafe-inline' https://unpkg.com https://telegram.org; connect-src 'self' https: wss:; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		} else {
			w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self' data:; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		}
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

func validShortNamePath(shortName string) bool {
	if shortName == "" || len(shortName) > 64 {
		return false
	}
	for _, r := range shortName {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '_' || r == '.':
		default:
			return false
		}
	}
	return true
}

func validSlugPath(slug string) bool {
	return links.ValidChatlistSlug(slug)
}

func validStarGiftSlugPath(slug string) bool {
	if slug == "" || len(slug) > domain.MaxStarGiftSlugBytes {
		return false
	}
	for _, r := range slug {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '.' || r == '_' || r == '-':
		default:
			return false
		}
	}
	return true
}

func validUsernamePath(username string) bool {
	return domain.ValidCollectibleUsername(domain.NormalizeUsername(username))
}

func linkKind(set domain.StickerSet) string {
	if set.Kind == domain.StickerSetKindEmoji || set.Emojis {
		return "addemoji"
	}
	return "addstickers"
}

func fallbackTitle(set domain.StickerSet) string {
	if title := strings.TrimSpace(set.Title); title != "" {
		return title
	}
	return set.ShortName
}

func kindLabel(lang Translator, set domain.StickerSet) string {
	switch {
	case set.Kind == domain.StickerSetKindEmoji || set.Emojis:
		return lang.Tr("kindEmojiSet")
	case set.Kind == domain.StickerSetKindMasks || set.Masks:
		return lang.Tr("kindMaskSet")
	default:
		return lang.Tr("kindStickerSet")
	}
}

func itemNoun(lang Translator, set domain.StickerSet, count int) string {
	if set.Kind == domain.StickerSetKindEmoji || set.Emojis {
		return lang.Tr("nounCustomEmoji")
	}
	if count == 1 {
		return lang.Tr("nounSticker")
	}
	return lang.Tr("nounStickers")
}

func (h *handler) appURL(kind, key, value string) string {
	return h.appLinks.Build(kind, url.Values{key: []string{value}})
}

func legacyTgURL(kind, key, value string) string {
	return schemeURL("tg", kind, key, value)
}

func schemeURL(scheme, kind, key, value string) string {
	return scheme + "://" + kind + "?" + key + "=" + url.QueryEscape(value)
}

type pageData struct {
	Translator
	AppName      string
	Title        string
	KindLabel    string
	Subtitle     string
	Description  string
	CanonicalURL string
	AppURL       template.URL
	LegacyTgURL  template.URL
	AppURLJS     template.JS
}

type usernamePageData struct {
	Translator
	AppName      string
	AppInitial   string
	Title        string
	Username     string
	Verified     bool
	Extra        string
	Description  string
	CanonicalURL string
	HomeURL      string
	PhotoURL     string
	Initials     string
	ButtonLabel  string
	AppURL       template.URL
	LegacyTgURL  template.URL
	WebURL       template.URL
	AppURLJS     template.JS
}

type usernameNotFoundPage struct {
	Translator
	AppName  string
	Username string
	HomeURL  string
}

func (h *handler) serveUsernameNotFound(w http.ResponseWriter, r *http.Request, username string) {
	lang := h.translatorFor(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=30, must-revalidate")
	// The body depends on Accept-Language, and the page is publicly cacheable,
	// so a shared cache must key on it (set before WriteHeader).
	w.Header().Add("Vary", "Accept-Language")
	w.WriteHeader(http.StatusNotFound)
	if err := h.templates.execute(w, "username-not-found", usernameNotFoundPage{
		Translator: lang,
		Username:   username, HomeURL: h.publicBaseURL + "/", AppName: h.appName,
	}); err != nil {
		h.logger.Error("Render public username not-found page failed", zap.String("username", username), zap.Error(err))
	}
}
