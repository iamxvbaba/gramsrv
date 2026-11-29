package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"go.uber.org/zap"

	"telesrv/internal/domain"
)

// MiniApps serves the local Telegram-style BotFather and Stickers surfaces.
// It intentionally contains no database code: write operations are delegated
// to the configured application services in miniapps_api.go.
type MiniApps struct {
	appName        string
	bots           MiniAppBotManager
	stickers       MiniAppStickerManager
	tokens         MiniAppBotTokenStore
	botFatherToken string
	stickersToken  string
	templates      *templateSet
}

// NewMiniAppsHandler preserves the small constructor used by embedders that
// only need the static pages. Configured deployments should use
// NewConfiguredMiniAppsHandler so writes are connected to Gramsrv services.
func NewMiniAppsHandler(appName string) http.Handler {
	return NewConfiguredMiniAppsHandler(MiniAppsConfig{AppName: appName})
}

func NewConfiguredMiniAppsHandler(cfg MiniAppsConfig) http.Handler {
	appName := strings.TrimSpace(cfg.AppName)
	if appName == "" {
		appName = "Gramsrv"
	}
	logger := cfg.Logger
	if logger == nil {
		logger = zap.NewNop()
	}
	templates, err := loadTemplateSet(strings.TrimSpace(cfg.CustomTemplatesDir), logger)
	if err != nil {
		logger.Warn("mini app templates are unavailable", zap.Error(err))
	}
	return &MiniApps{
		appName: appName, bots: cfg.Bots, stickers: cfg.Stickers, tokens: cfg.Tokens,
		botFatherToken: strings.TrimSpace(cfg.BotFatherToken), stickersToken: strings.TrimSpace(cfg.StickersToken),
		templates: templates,
	}
}

func (m *MiniApps) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if m == nil {
		http.NotFound(w, r)
		return
	}
	switch {
	case r.Method == http.MethodGet && (r.URL.Path == "/botfather" || r.URL.Path == "/botfather/"):
		m.servePage(w, "botfather-miniapp", botFatherPage{AppName: m.appName})
	case r.Method == http.MethodGet && (r.URL.Path == "/stickers" || r.URL.Path == "/stickers/"):
		m.servePage(w, "stickers-miniapp", stickersPage{AppName: m.appName})
	case r.Method == http.MethodGet && r.URL.Path == "/api/miniapps/botfather/status":
		_, tokenErr := m.botToken(r.Context(), domain.BotFatherUserID)
		configured := m.bots != nil && tokenErr == nil
		message := "Bot management is configured on Gramsrv."
		if !configured {
			message = "Bot management needs a server-side Mini App bot token."
		}
		writeMiniJSON(w, http.StatusOK, map[string]any{
			"provider": "gramsrv", "mode": "database", "telegram": false,
			"configured": configured, "message": message,
		})
	case r.Method == http.MethodPost && r.URL.Path == "/api/miniapps/botfather/validate":
		m.validateBotToken(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/miniapps/botfather/bots":
		m.listBots(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/miniapps/botfather/bots":
		m.createBot(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/miniapps/stickers":
		m.listStickerCatalog(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/miniapps/stickers/mine":
		m.listMyStickerSets(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/miniapps/stickers":
		m.createStickerSet(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/miniapps/stickers/"):
		m.stickerSet(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (m *MiniApps) servePage(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	var body bytes.Buffer
	if m.templates == nil || m.templates.execute(&body, name, data) != nil {
		return
	}
	// Telegram puts tgWebAppData in the URL fragment when opening the webapp.
	// Bootstrap it before the page script reads Telegram.WebApp.initData.
	const bootstrap = `<script>(function(){if(window.Telegram&&window.Telegram.WebApp&&window.Telegram.WebApp.initData)return;var h=location.hash.slice(1),p=new URLSearchParams(h),d=p.get('tgWebAppData');if(d){window.Telegram=window.Telegram||{};window.Telegram.WebApp=window.Telegram.WebApp||{};window.Telegram.WebApp.initData=d;window.Telegram.WebApp.ready=function(){}}})();</script>`
	dataBytes := bytes.Replace(body.Bytes(), []byte("<body>"), []byte("<body>"+bootstrap), 1)
	_, _ = w.Write(dataBytes)
}

func (m *MiniApps) validateBotToken(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 2<<10)
	var input struct {
		Token string `json:"token"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		writeMiniJSON(w, http.StatusBadRequest, map[string]any{"valid": false, "error": "invalid request"})
		return
	}
	token := strings.TrimSpace(input.Token)
	match := botTokenPattern.FindStringSubmatch(token)
	if match == nil {
		writeMiniJSON(w, http.StatusOK, map[string]any{"valid": false, "message": "Token format is not valid."})
		return
	}
	botID, _ := strconv.ParseInt(match[1], 10, 64)
	writeMiniJSON(w, http.StatusOK, map[string]any{
		"valid": true, "bot_id": botID,
		"message": "Format is valid. No request was sent to Telegram and the token was not stored.",
	})
}

func writeMiniJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeMiniAPIError(w http.ResponseWriter, status int, message string) {
	writeMiniJSON(w, status, map[string]any{"error": message})
}

var botTokenPattern = regexp.MustCompile(`^([0-9]{5,12}):[A-Za-z0-9_-]{20,}$`)

type botFatherPage struct{ AppName string }
type stickersPage struct{ AppName string }
