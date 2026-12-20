package botapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	neturl "net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.uber.org/zap"

	"telesrv/internal/domain"
)

type BotsService interface {
	BotInfo(ctx context.Context, botUserID int64) (domain.BotProfile, bool, error)
	SetBotCommands(ctx context.Context, botUserID int64, commands []domain.BotCommand) (int, error)
	GetBotCommands(ctx context.Context, botUserID int64) ([]domain.BotCommand, error)
	SetBotCommandsForScope(ctx context.Context, botUserID int64, scope domain.BotCommandScope, commands []domain.BotCommand) (int, error)
	GetBotCommandsForScope(ctx context.Context, botUserID int64, scope domain.BotCommandScope) ([]domain.BotCommand, error)
	SetBotMenuButton(ctx context.Context, botUserID int64, button domain.BotMenuButton) (int, error)
	GetBotMenuButton(ctx context.Context, botUserID int64) (domain.BotMenuButton, error)
	SetBotMenuButtonForUser(ctx context.Context, botUserID, userID int64, button domain.BotMenuButton) (int, error)
	GetBotMenuButtonForUser(ctx context.Context, botUserID, userID int64) (domain.BotMenuButton, error)
	GetBotInfo(ctx context.Context, botUserID int64) (name, about, description string, err error)
	SetBotInfo(ctx context.Context, botUserID int64, upd domain.BotInfoUpdate) (int, error)
	BotEmojiStatusPermission(ctx context.Context, botUserID, userID int64) (bool, error)
	// Default administrator rights a bot requests for itself, per group/channel
	// scope (Bot API set/getMyDefaultAdministratorRights).
	SetBotDefaultAdminRights(ctx context.Context, botUserID int64, forChannels bool, rights domain.ChannelAdminRights) error
	GetBotDefaultAdminRights(ctx context.Context, botUserID int64, forChannels bool) (domain.ChannelAdminRights, bool, error)
}

type UsersService interface {
	UpdateEmojiStatus(ctx context.Context, userID int64, status domain.UserEmojiStatus) (domain.User, error)
}

type InvoiceService interface {
	BotAPISendInvoice(ctx context.Context, botID, chatID int64, title, description, payload string, amount int64) (domain.Message, error)
	BotAPIRefundStarPayment(ctx context.Context, botID, userID int64, telegramPaymentChargeID string) (bool, error)
}

// StarGiftGatewayService exposes the Star Gift catalog and purchase to bots. It is
// optional so lightweight Bot API gateways retain the smaller core interface; the
// production RPC router implements it through the same durable Stars payment
// pipeline as MTProto payments.sendStarsForm.
type StarGiftGatewayService interface {
	BotAPIAvailableGifts(ctx context.Context) ([]domain.StarGift, error)
	// BotAPISendStarGift purchases and sends one gift out of the bot's Stars
	// balance. userID and chatID are the two mutually exclusive Bot API recipient
	// selectors; the gateway resolves whichever is non-zero into a peer. requestID
	// is the telesrv idempotency key (empty means "charge again").
	BotAPISendStarGift(ctx context.Context, botID, giftID, userID, chatID int64, payForUpgrade bool, message domain.PremiumGiftMessage, requestID string) (bool, error)
}

type WebAppService interface {
	AnswerWebAppQueryFromBotAPI(ctx context.Context, botID int64, webAppQueryID string, result domain.BotInlineResult) (inlineMessageID string, err error)
	SavePreparedInlineMessageFromBotAPI(ctx context.Context, botID, userID int64, result domain.BotInlineResult, peerTypes []string) (id string, expireDate int, err error)
}

type GatewayService interface {
	BotAPISelf(ctx context.Context, botID int64) (domain.User, error)
	// BotAPIDropPendingUpdates discards the queue the bot has not confirmed, which
	// is what dropPendingUpdates does in the Bot API.
	BotAPIDropPendingUpdates(ctx context.Context, botID int64) error
	BotAPIUpdates(ctx context.Context, botID int64, offset int64) ([]domain.UpdateEvent, error)
	BotAPISendMessage(ctx context.Context, botID, chatID int64, text string, entities []domain.MessageEntity, replyMarkup *domain.MessageReplyMarkup, disableWebPagePreview, silent bool, replyToMessageID int) (domain.Message, error)
	BotAPISendRichMessage(ctx context.Context, botID, chatID int64, rich domain.BotAPIRichMessageInput, replyMarkup *domain.MessageReplyMarkup, silent, noForwards bool, replyToMessageID int, effectID int64) (domain.Message, error)
	BotAPISendMedia(ctx context.Context, botID, chatID int64, kind, locationKey, remoteURL, fileName, mimeType string, fileBytes []byte, caption string, entities []domain.MessageEntity, replyMarkup *domain.MessageReplyMarkup, silent bool, replyToMessageID int) (domain.Message, error)
	BotAPIEditMessageText(ctx context.Context, botID, chatID int64, messageID int, text string, entities []domain.MessageEntity, setReplyMarkup bool, replyMarkup *domain.MessageReplyMarkup, disableWebPagePreview bool) (domain.Message, error)
	BotAPIEditRichMessage(ctx context.Context, botID, chatID int64, messageID int, rich domain.BotAPIRichMessageInput, setReplyMarkup bool, replyMarkup *domain.MessageReplyMarkup) (domain.Message, error)
	BotAPIEditInlineMessageText(ctx context.Context, botID int64, inlineMessageID domain.BotInlineMessageID, text string, entities []domain.MessageEntity, setReplyMarkup bool, replyMarkup *domain.MessageReplyMarkup, disableWebPagePreview bool) (bool, error)
	BotAPIEditInlineRichMessage(ctx context.Context, botID int64, inlineMessageID domain.BotInlineMessageID, rich domain.BotAPIRichMessageInput, setReplyMarkup bool, replyMarkup *domain.MessageReplyMarkup) (bool, error)
	BotAPIDeleteMessage(ctx context.Context, botID, chatID int64, messageID int) (bool, error)
	BotAPIAnswerCallbackQuery(ctx context.Context, botID int64, callbackQueryID, text, url string, showAlert bool, cacheTime int) (bool, error)
	BotAPIAnswerPreCheckoutQuery(ctx context.Context, botID int64, queryID string, ok bool, errorMessage string) (bool, error)
	BotAPIGetFile(ctx context.Context, botID int64, locationKey string, offset int64, limit int) (domain.FileChunk, bool, error)
}

// MessageActionGatewayService carries the Bot API methods that act on an
// existing chat or message instead of sending a new one: sendChatAction,
// editMessageCaption and editMessageReplyMarkup (gramsrv#137). Like the other
// optional surfaces it is reached by type assertion; gateway_contract_test
// pins the production Router to it.
type MessageActionGatewayService interface {
	BotAPISendChatAction(ctx context.Context, botID, chatID int64, action domain.BotAPIChatAction, topMessageID int) (bool, error)
	BotAPIEditMessageCaption(ctx context.Context, botID, chatID int64, messageID int, caption string, entities []domain.MessageEntity, setReplyMarkup bool, replyMarkup *domain.MessageReplyMarkup) (domain.Message, error)
	BotAPIEditMessageReplyMarkup(ctx context.Context, botID, chatID int64, messageID int, replyMarkup *domain.MessageReplyMarkup) (domain.Message, error)
}

type EphemeralGatewayService interface {
	BotAPISendEphemeral(ctx context.Context, input domain.BotAPIEphemeralSendInput) (domain.EphemeralMessage, error)
	BotAPIEditEphemeral(ctx context.Context, input domain.BotAPIEphemeralEditInput) (bool, error)
	BotAPIDeleteEphemeral(ctx context.Context, botUserID, chatID, receiverUserID int64, messageID int) (bool, error)
}

// PremiumGatewayService is optional so lightweight Bot API gateways retain the
// smaller core interface. The production RPC router implements it through the
// same durable Premium payment pipeline as MTProto payments.sendStarsForm.
type PremiumGatewayService interface {
	BotAPIGiftPremiumSubscription(
		ctx context.Context,
		botID, userID int64,
		monthCount int,
		starCount int64,
		message domain.PremiumGiftMessage,
		requestID string,
	) (bool, error)
}

type GatewayUpdateWaiter interface {
	BotAPIUpdateWaitVersion(botID int64) uint64
	WaitBotAPIUpdate(ctx context.Context, botID int64, version uint64, timeout time.Duration) bool
}

type GatewayUpdateControl interface {
	BotAPISetAllowedUpdates(ctx context.Context, botID int64, allowed []domain.BotAPIUpdateKind) error
	BotAPIDropPendingUpdates(ctx context.Context, botID int64) error
	BotAPIPendingUpdateCount(ctx context.Context, botID int64) (int, error)
}

type GatewayPollLease interface {
	AcquireBotAPIPollLease(ctx context.Context, botID int64, owner string, ttl time.Duration) (bool, error)
	ReleaseBotAPIPollLease(ctx context.Context, botID int64, owner string) error
}

type GatewayWebhookControl interface {
	BotAPISetWebhook(ctx context.Context, config domain.BotAPIWebhook, dropPending bool) error
	BotAPIDeleteWebhook(ctx context.Context, botID int64, dropPending bool) error
	BotAPIWebhook(ctx context.Context, botID int64) (domain.BotAPIWebhook, bool, error)
	ListDueBotAPIWebhooks(ctx context.Context, limit int) ([]domain.BotAPIWebhook, error)
	AcquireBotAPIWebhookLease(ctx context.Context, botID int64, owner string, ttl time.Duration) (bool, error)
	ReleaseBotAPIWebhookLease(ctx context.Context, botID int64, owner string) error
	RecordBotAPIWebhookFailure(ctx context.Context, botID int64, owner string, nextAttempt time.Time, message string) error
	RecordBotAPIWebhookSuccess(ctx context.Context, botID int64, owner string, nextAttempt time.Time) error
	ConfirmBotAPIWebhookDelivery(ctx context.Context, botID, updateID int64) error
}

// Option configures the Bot API gateway.
type Option func(*handler)

// WithPrivateWebhookNetworks permits internal webhook destinations for trusted
// self-hosted bots. It grants every bot access to the server's network.
func WithPrivateWebhookNetworks(allow bool) Option {
	return func(h *handler) { h.webhookClient = webhookHTTPClient(allow) }
}

func Start(ctx context.Context, addr string, bots BotsService, users UsersService, webapps WebAppService, invoices InvoiceService, gateway GatewayService, logger *zap.Logger, options ...Option) (*http.Server, error) {
	if strings.TrimSpace(addr) == "" {
		return nil, nil
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	handler := &handler{bots: bots, users: users, webapps: webapps, invoices: invoices, gateway: gateway, logger: logger, webhookClient: newWebhookHTTPClient()}
	for _, option := range options {
		option(handler)
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           handler.routes(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	go func() {
		logger.Info("Bot API gateway enabled", zap.String("addr", addr))
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Warn("Bot API gateway exited", zap.Error(err))
		}
	}()
	if webhooks, ok := gateway.(GatewayWebhookControl); ok {
		go runWebhookDispatcher(ctx, webhooks, gateway, handler.webhookClient, logger.Named("webhook"))
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	return srv, nil
}

type handler struct {
	invoices      InvoiceService
	bots          BotsService
	users         UsersService
	webapps       WebAppService
	gateway       GatewayService
	logger        *zap.Logger
	polls         botAPIPollRegistry
	webhookClient *http.Client
	freezes       BotAPIFreezeChecker
	freezePolicy  string
}

// BotAPIFreezeChecker reports whether a bot or its owner is frozen.
type BotAPIFreezeChecker interface {
	AccountFreeze(ctx context.Context, userID int64) (domain.AccountFreeze, bool, error)
}

// WithFreezeChecker installs the freeze lookup for Bot API requests. Under the
// default "ban" policy every request from a frozen bot or owner is refused with
// 401 BOT_BANNED; under "readonly" only write methods are refused.
func WithFreezeChecker(checker BotAPIFreezeChecker) Option {
	return func(h *handler) { h.freezes = checker }
}

// WithFrozenAccountPolicy selects how a frozen bot or owner is handled.
// "readonly" permits the finite set of Bot API read methods and refuses every
// other method with 401 BOT_BANNED; any other value (including the default
// empty value) refuses all methods.
func WithFrozenAccountPolicy(policy string) Option {
	return func(h *handler) { h.freezePolicy = strings.ToLower(strings.TrimSpace(policy)) }
}

// botAPIReadOnlyMethods is the complete set of Bot API methods that do not
// mutate state. Any method not listed here is treated as a write so a new or
// unknown method cannot bypass the frozen-account gate in readonly mode.
var botAPIReadOnlyMethods = map[string]struct{}{
	"getme":                           {},
	"getmyname":                       {},
	"getmydescription":                {},
	"getmyshortdescription":           {},
	"getmycommands":                   {},
	"getmydefaultadministratorrights": {},
	"getchat":                         {},
	"getchatmembercount":              {},
	"getchatadministrators":           {},
	"getchatmember":                   {},
	"getuserchatboosts":               {},
	"getuserprofilephotos":            {},
	"getforumtopiciconstickers":       {},
	"getchatmenubutton":               {},
	"getupdates":                      {},
	"getfile":                         {},
	"getwebhookinfo":                  {},
	"getstartransactions":             {},
	"getavailablegifts":               {},
	"getmystarbalance":                {},
}

func botAPIReadOnlyMethod(method string) bool {
	_, ok := botAPIReadOnlyMethods[strings.ToLower(strings.TrimSpace(method))]
	return ok
}

// botBanned reports whether the bot or its owner is frozen for method. A lookup
// failure is distinguished from a freeze so the caller can return 500, not 401.
func (h *handler) botBanned(ctx context.Context, botID int64, method string) (bool, error) {
	if h.freezes == nil {
		return false, nil
	}
	if h.freezePolicy == "readonly" && botAPIReadOnlyMethod(method) {
		return false, nil
	}
	profile, found, err := h.bots.BotInfo(ctx, botID)
	if err != nil {
		return false, err
	}
	if !found {
		return true, nil
	}
	for _, id := range []int64{botID, profile.OwnerUserID} {
		if id == 0 {
			continue
		}
		freeze, ok, err := h.freezes.AccountFreeze(ctx, id)
		if err != nil {
			return false, err
		}
		if ok && freeze.Frozen {
			return true, nil
		}
	}
	return false, nil
}

type botAPIPollRegistry struct {
	mu     sync.Mutex
	active map[int64]struct{}
}

func (p *botAPIPollRegistry) acquire(botID int64) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active == nil {
		p.active = make(map[int64]struct{})
	}
	if _, exists := p.active[botID]; exists {
		return false
	}
	p.active[botID] = struct{}{}
	return true
}

func (p *botAPIPollRegistry) release(botID int64) {
	p.mu.Lock()
	delete(p.active, botID)
	p.mu.Unlock()
}

const (
	maxBotAPIUploadBytes          = 25 << 20
	maxBotAPIRequestOverheadBytes = 1 << 20
	maxBotAPIRequestBytes         = maxBotAPIUploadBytes + maxBotAPIRequestOverheadBytes
	botAPILongPollFallback        = 5 * time.Second
)

// botAPIMultipartSem bounds concurrent multipart parsing/copying so bursts of
// 25 MiB uploads cannot multiply memory usage without limit.
var botAPIMultipartSem = make(chan struct{}, 8)

type uploadedFile struct {
	Name     string
	MimeType string
	Bytes    []byte
}

func (h *handler) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", h.handle)
	return mux
}

func (h *handler) handle(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBotAPIRequestBytes)
	if strings.HasPrefix(r.URL.Path, "/file/bot") {
		h.downloadFile(w, r)
		return
	}
	token, method, ok := splitBotPath(r.URL.Path)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "METHOD_NOT_FOUND")
		return
	}
	botID, ok := h.authenticate(r.Context(), token)
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "ACCESS_TOKEN_INVALID")
		return
	}
	method = strings.ToLower(method)
	if banned, err := h.botBanned(r.Context(), botID, method); err != nil {
		h.logger.Error("bot api freeze lookup failed", zap.Int64("bot_id", botID), zap.Error(err))
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
		return
	} else if banned {
		writeAPIError(w, http.StatusUnauthorized, "BOT_BANNED")
		return
	}
	switch method {
	case "getme":
		h.getMe(w, r, botID)
	case "getmyname":
		h.getMyName(w, r, botID)
	case "setmyname":
		h.setMyName(w, r, botID)
	case "getmydescription":
		h.getMyDescription(w, r, botID)
	case "setmydescription":
		h.setMyDescription(w, r, botID)
	case "getmyshortdescription":
		h.getMyShortDescription(w, r, botID)
	case "setmyshortdescription":
		h.setMyShortDescription(w, r, botID)
	case "setmycommands":
		h.setMyCommands(w, r, botID)
	case "deletemycommands":
		h.deleteMyCommands(w, r, botID)
	case "getmycommands":
		h.getMyCommands(w, r, botID)
	case "getchat":
		h.getChat(w, r, botID)
	case "getchatmembercount":
		h.getChatMemberCount(w, r, botID)
	case "getchatadministrators":
		h.getChatAdministrators(w, r, botID)
	case "getchatmember":
		h.getChatMember(w, r, botID)
	case "getuserchatboosts":
		h.getUserChatBoosts(w, r, botID)
	case "getuserprofilephotos":
		h.getUserProfilePhotos(w, r, botID)
	case "leavechat":
		h.leaveChat(w, r, botID)
	case "setchattitle":
		h.setChatTitle(w, r, botID)
	case "setchatdescription":
		h.setChatDescription(w, r, botID)
	case "setchatphoto":
		h.setChatPhoto(w, r, botID)
	case "deletechatphoto":
		h.deleteChatPhoto(w, r, botID)
	case "pinchatmessage":
		h.pinChatMessage(w, r, botID)
	case "unpinchatmessage":
		h.unpinChatMessage(w, r, botID)
	case "unpinallchatmessages":
		h.unpinAllChatMessages(w, r, botID)
	case "banchatmember":
		h.banChatMember(w, r, botID)
	case "unbanchatmember":
		h.unbanChatMember(w, r, botID)
	case "restrictchatmember":
		h.restrictChatMember(w, r, botID)
	case "promotechatmember":
		h.promoteChatMember(w, r, botID)
	case "setchatpermissions":
		h.setChatPermissions(w, r, botID)
	case "getforumtopiciconstickers":
		h.getForumTopicIconStickers(w, r, botID)
	case "createforumtopic":
		h.createForumTopic(w, r, botID)
	case "editforumtopic":
		h.editForumTopic(w, r, botID)
	case "closeforumtopic":
		h.closeForumTopic(w, r, botID)
	case "reopenforumtopic":
		h.reopenForumTopic(w, r, botID)
	case "deleteforumtopic":
		h.deleteForumTopic(w, r, botID)
	case "editgeneralforumtopic":
		h.editGeneralForumTopic(w, r, botID)
	case "closegeneralforumtopic":
		h.closeGeneralForumTopic(w, r, botID)
	case "reopengeneralforumtopic":
		h.reopenGeneralForumTopic(w, r, botID)
	case "hidegeneralforumtopic":
		h.hideGeneralForumTopic(w, r, botID)
	case "unhidegeneralforumtopic":
		h.unhideGeneralForumTopic(w, r, botID)
	case "getmydefaultadministratorrights":
		h.getMyDefaultAdministratorRights(w, r, botID)
	case "setmydefaultadministratorrights":
		h.setMyDefaultAdministratorRights(w, r, botID)
	case "close":
		h.closeBot(w, r, botID)
	case "logout":
		h.logOutBot(w, r, botID)
	case "forwardmessage":
		h.forwardMessage(w, r, botID)
	case "forwardmessages":
		h.forwardMessages(w, r, botID)
	case "copymessage":
		h.copyMessage(w, r, botID)
	case "copymessages":
		h.copyMessages(w, r, botID)
	case "getupdates":
		h.getUpdates(w, r, botID)
	case "sendmessage":
		h.sendMessage(w, r, botID)
	case "sendrichmessage":
		h.sendRichMessage(w, r, botID)
	case "sendphoto":
		h.sendMedia(w, r, botID, "photo")
	case "sendanimation":
		h.sendMedia(w, r, botID, "animation")
	case "sendaudio":
		h.sendMedia(w, r, botID, "audio")
	case "senddocument":
		h.sendMedia(w, r, botID, "document")
	case "sendlivephoto":
		h.sendMedia(w, r, botID, "live_photo")
	case "sendsticker":
		h.sendMedia(w, r, botID, "sticker")
	case "sendvideo":
		h.sendMedia(w, r, botID, "video")
	case "sendvideonote":
		h.sendMedia(w, r, botID, "video_note")
	case "sendvoice":
		h.sendMedia(w, r, botID, "voice")
	case "sendmediagroup":
		h.sendMediaGroup(w, r, botID)
	case "senddice":
		h.sendDice(w, r, botID)
	case "sendpoll":
		h.sendPoll(w, r, botID)
	case "stoppoll":
		h.stopPoll(w, r, botID)
	case "sendcontact":
		h.sendEphemeralContact(w, r, botID)
	case "sendlocation":
		h.sendEphemeralLocation(w, r, botID, false)
	case "sendvenue":
		h.sendEphemeralLocation(w, r, botID, true)
	case "editmessagemedia":
		h.editMessageMedia(w, r, botID)
	case "editmessagelivelocation":
		h.editMessageLiveLocation(w, r, botID)
	case "stopmessagelivelocation":
		h.stopMessageLiveLocation(w, r, botID)
	case "editmessagetext":
		h.editMessageText(w, r, botID)
	case "editmessagecaption":
		h.editMessageCaption(w, r, botID)
	case "editmessagereplymarkup":
		h.editMessageReplyMarkup(w, r, botID)
	case "sendchataction":
		h.sendChatAction(w, r, botID)
	case "setmessagereaction":
		h.setMessageReaction(w, r, botID)
	case "deletemessage":
		h.deleteMessage(w, r, botID)
	case "editephemeralmessagetext":
		h.editEphemeralMessage(w, r, botID, "text")
	case "editephemeralmessagemedia":
		h.editEphemeralMessage(w, r, botID, "media")
	case "editephemeralmessagecaption":
		h.editEphemeralMessage(w, r, botID, "caption")
	case "editephemeralmessagereplymarkup":
		h.editEphemeralMessage(w, r, botID, "reply_markup")
	case "deleteephemeralmessage":
		h.deleteEphemeralMessage(w, r, botID)
	case "answercallbackquery":
		h.answerCallbackQuery(w, r, botID)
	case "getfile":
		h.getFile(w, r, botID)
	case "droppendingupdates":
		h.dropPendingUpdates(w, r, botID)
	case "deletewebhook":
		h.deleteWebhook(w, r, botID)
	case "getwebhookinfo":
		h.getWebhookInfo(w, r, botID)
	case "setwebhook":
		h.setWebhook(w, r, botID)
	case "setchatmenubutton":
		h.setChatMenuButton(w, r, botID)
	case "getchatmenubutton":
		h.getChatMenuButton(w, r, botID)
	case "setuseremojistatus":
		h.setUserEmojiStatus(w, r, botID)
	case "answerwebappquery":
		h.answerWebAppQuery(w, r, botID)
	case "savepreparedinlinemessage":
		h.savePreparedInlineMessage(w, r, botID)
	case "getstartransactions":
		h.getStarTransactions(w, r, botID)
	case "createinvoicelink":
		h.createInvoiceLink(w, r, botID)
	case "getavailablegifts":
		h.getAvailableGifts(w, r, botID)
	case "sendgift":
		h.sendGift(w, r, botID)
	case "giftpremiumsubscription":
		h.giftPremiumSubscription(w, r, botID)
	case "sendinvoice":
		h.sendInvoice(w, r, botID)
	case "refundstarpayment":
		h.refundStarPayment(w, r, botID)
	case "getmystarbalance":
		h.getMyStarBalance(w, r, botID)
	case "answerprecheckoutquery":
		h.answerPreCheckoutQuery(w, r, botID)
	case "answershippingquery":
		// Shipping never becomes part of a Stars purchase: telesrv settles XTR
		// only, so there is no shipping step to answer.
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
	default:
		writeAPIError(w, http.StatusNotFound, "METHOD_NOT_FOUND")
	}
}

func (h *handler) giftPremiumSubscription(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.gateway.(PremiumGatewayService)
	if !ok {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	userID, err := strconv.ParseInt(strings.TrimSpace(values["user_id"]), 10, 64)
	if err != nil || userID <= 0 {
		writeAPIError(w, http.StatusBadRequest, "USER_ID_INVALID")
		return
	}
	monthCount, err := strconv.Atoi(strings.TrimSpace(values["month_count"]))
	if err != nil || monthCount <= 0 || monthCount > domain.MaxPremiumPlanMonths {
		writeAPIError(w, http.StatusBadRequest, "MONTH_COUNT_INVALID")
		return
	}
	starCount, err := strconv.ParseInt(strings.TrimSpace(values["star_count"]), 10, 64)
	if err != nil || starCount <= 0 || starCount > domain.MaxPremiumPlanAmountStars {
		writeAPIError(w, http.StatusBadRequest, "STAR_COUNT_INVALID")
		return
	}
	text, entities, err := botAPIFormattedTextRaw(
		values["text"], values["text_parse_mode"], values["text_entities"],
		domain.MaxPremiumGiftMessageRunes, false,
	)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !premiumGiftBotAPIEntitiesAllowed(entities) {
		writeAPIError(w, http.StatusBadRequest, "ENTITY_TYPE_UNSUPPORTED")
		return
	}
	requestID := strings.TrimSpace(values["request_id"])
	headerID := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if requestID != "" && headerID != "" && requestID != headerID {
		writeAPIError(w, http.StatusBadRequest, "IDEMPOTENCY_KEY_INVALID")
		return
	}
	if requestID == "" {
		requestID = headerID
	}
	if requestID == "" {
		requestID = randomBotAPIOwner()
	}
	if !validBotAPIIdempotencyKey(requestID) {
		writeAPIError(w, http.StatusBadRequest, "IDEMPOTENCY_KEY_INVALID")
		return
	}
	success, err := gateway.BotAPIGiftPremiumSubscription(
		r.Context(),
		botID,
		userID,
		monthCount,
		starCount,
		domain.PremiumGiftMessage{Text: text, Entities: entities},
		requestID,
	)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, success)
}

// sendGift implements the Bot API sendGift: a bot buys a star gift from its own Stars balance
// and sends it to a user or channel.
//
// Parameters follow the official Bot API shape: gift_id is required, user_id and chat_id are
// mutually exclusive, pay_for_upgrade buys a collectible upgrade, and
// text/text_parse_mode/text_entities is the short text shown with the gift. request_id and the
// Idempotency-Key header are telesrv idempotency extensions with the same semantics as
// giftPremiumSubscription: the same key with the same request returns true and charges no more,
// while the same key with a different request errors.
func (h *handler) sendGift(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.gateway.(StarGiftGatewayService)
	if !ok {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	giftID, err := strconv.ParseInt(strings.TrimSpace(values["gift_id"]), 10, 64)
	if err != nil || giftID <= 0 {
		writeAPIError(w, http.StatusBadRequest, "GIFT_ID_INVALID")
		return
	}
	userID, userErr := botAPIOptionalInt64(values["user_id"])
	chatID, chatErr := botAPIOptionalInt64(values["chat_id"])
	// Giving neither or both is not a valid request: in the official model they are mutually exclusive, and the recipient cannot be determined when missing.
	if userErr != nil || chatErr != nil ||
		(userID == 0 && chatID == 0) || (userID != 0 && chatID != 0) {
		writeAPIError(w, http.StatusBadRequest, "CHAT_ID_INVALID")
		return
	}
	text, entities, err := botAPIFormattedTextRaw(
		values["text"], values["text_parse_mode"], values["text_entities"],
		domain.MaxPremiumGiftMessageRunes, false,
	)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !premiumGiftBotAPIEntitiesAllowed(entities) {
		writeAPIError(w, http.StatusBadRequest, "ENTITY_TYPE_UNSUPPORTED")
		return
	}
	requestID, err := botAPIRequestID(r, values)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	success, err := gateway.BotAPISendStarGift(
		r.Context(),
		botID,
		giftID,
		userID,
		chatID,
		apiBool(values["pay_for_upgrade"]),
		domain.PremiumGiftMessage{Text: text, Entities: entities},
		requestID,
	)
	if err != nil {
		// STAR_GIFT_UNAVAILABLE means the gift subsystem itself is unavailable (the
		// catalog/journal is not responding), not that the request was invalid: 500,
		// otherwise the bot would think its call was wrong.
		if description := apiErrorDescription(err); description == "STAR_GIFT_UNAVAILABLE" {
			writeAPIError(w, http.StatusInternalServerError, description)
			return
		} else {
			writeAPIError(w, http.StatusBadRequest, description)
			return
		}
	}
	writeAPIOK(w, success)
}

// botAPIOptionalInt64 parses an optional integer field: an empty value means "not provided", while invalid content is an error.
func botAPIOptionalInt64(raw string) (int64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	value, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil {
		return 0, err
	}
	return value, nil
}

// botAPIRequestID normalizes the idempotency key: when both the local request_id and the
// Idempotency-Key header are present they must agree, and when missing a random key is generated --
// a retry with no key charges again, so it is better to give every call a unique key.
func botAPIRequestID(r *http.Request, values map[string]string) (string, error) {
	requestID := strings.TrimSpace(values["request_id"])
	headerID := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if requestID != "" && headerID != "" && requestID != headerID {
		return "", errors.New("IDEMPOTENCY_KEY_INVALID")
	}
	if requestID == "" {
		requestID = headerID
	}
	if requestID == "" {
		requestID = randomBotAPIOwner()
	}
	if !validBotAPIIdempotencyKey(requestID) {
		return "", errors.New("IDEMPOTENCY_KEY_INVALID")
	}
	return requestID, nil
}

func premiumGiftBotAPIEntitiesAllowed(entities []domain.MessageEntity) bool {
	for _, entity := range entities {
		if !domain.PremiumGiftEntityTypeAllowed(entity.Type) {
			return false
		}
	}
	return true
}

func validBotAPIIdempotencyKey(value string) bool {
	if value == "" || len(value) > 128 {
		return false
	}
	for _, r := range value {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			continue
		}
		switch r {
		case '-', '_', '.', ':':
		default:
			return false
		}
	}
	return true
}

func splitBotPath(path string) (token, method string, ok bool) {
	rest := strings.TrimPrefix(path, "/bot")
	rest = strings.TrimPrefix(rest, "/")
	if rest == "" {
		return "", "", false
	}
	token, method, found := strings.Cut(rest, "/")
	if !found || token == "" || method == "" {
		return "", "", false
	}
	return token, method, true
}

func splitFilePath(path string) (token, fileID string, ok bool) {
	rest := strings.TrimPrefix(path, "/file/bot")
	rest = strings.TrimPrefix(rest, "/")
	token, fileID, found := strings.Cut(rest, "/")
	if !found || token == "" || fileID == "" || strings.Contains(fileID, "/") {
		return "", "", false
	}
	return token, fileID, true
}

func (h *handler) getMe(w http.ResponseWriter, r *http.Request, botID int64) {
	if h.gateway == nil {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return
	}
	u, err := h.gateway.BotAPISelf(r.Context(), botID)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, apiUser(u))
}

func (h *handler) getUpdates(w http.ResponseWriter, r *http.Request, botID int64) {
	if h.gateway == nil {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	var offset int64
	if raw := strings.TrimSpace(values["offset"]); raw != "" {
		offset, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || offset < -10000 {
			writeAPIError(w, http.StatusBadRequest, "OFFSET_INVALID")
			return
		}
	}
	limit := apiInt(values["limit"], 100)
	if limit <= 0 {
		limit = 100
	}
	if limit > 100 {
		limit = 100
	}
	timeoutSeconds := apiInt(values["timeout"], 0)
	if timeoutSeconds < 0 {
		timeoutSeconds = 0
	}
	if timeoutSeconds > 50 {
		timeoutSeconds = 50
	}
	if !h.polls.acquire(botID) {
		writeAPIError(w, http.StatusConflict, "CONFLICT: another getUpdates request is active")
		return
	}
	defer h.polls.release(botID)
	if leases, ok := h.gateway.(GatewayPollLease); ok {
		owner := randomBotAPIOwner()
		leaseTTL := time.Duration(timeoutSeconds)*time.Second + 30*time.Second
		acquired, err := leases.AcquireBotAPIPollLease(r.Context(), botID, owner, leaseTTL)
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
			return
		}
		if !acquired {
			writeAPIError(w, http.StatusConflict, "CONFLICT: another getUpdates request is active")
			return
		}
		defer func() {
			releaseCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := leases.ReleaseBotAPIPollLease(releaseCtx, botID, owner); err != nil {
				h.logger.Warn("release bot api poll lease", zap.Int64("bot_user_id", botID), zap.Error(err))
			}
		}()
	}
	if webhooks, ok := h.gateway.(GatewayWebhookControl); ok {
		if _, configured, err := webhooks.BotAPIWebhook(r.Context(), botID); err != nil {
			writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
			return
		} else if configured {
			writeAPIError(w, http.StatusConflict, "CONFLICT: can't use getUpdates method while webhook is active")
			return
		}
	}
	if raw, present := values["allowed_updates"]; present {
		allowed, err := parseAllowedUpdates(raw)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err.Error())
			return
		}
		control, ok := h.gateway.(GatewayUpdateControl)
		if !ok {
			writeAPIError(w, http.StatusNotImplemented, "ALLOWED_UPDATES_UNSUPPORTED")
			return
		}
		if err := control.BotAPISetAllowedUpdates(r.Context(), botID, allowed); err != nil {
			writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
			return
		}
	}
	deadline := time.Now().Add(time.Duration(timeoutSeconds) * time.Second)
	for {
		version := botAPIUpdateWaitVersion(h.gateway, botID)
		events, err := h.gateway.BotAPIUpdates(r.Context(), botID, offset)
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
			return
		}
		updates := apiUpdates(events, limit)
		if len(updates) > 0 || timeoutSeconds == 0 || time.Now().After(deadline) {
			writeAPIOK(w, updates)
			return
		}
		waitForBotAPIUpdate(r.Context(), h.gateway, botID, version, time.Until(deadline))
	}
}

func randomBotAPIOwner() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return fmt.Sprintf("%x", raw[:])
	}
	return fmt.Sprintf("fallback-%d", time.Now().UnixNano())
}

// dropPendingUpdates implements the Bot API dropPendingUpdates. It discards the
// queued updates the bot has not confirmed yet, which is how a bot that fell
// behind stops trying to work through a backlog.
func (h *handler) dropPendingUpdates(w http.ResponseWriter, r *http.Request, botID int64) {
	if h.gateway == nil {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return
	}
	if err := h.gateway.BotAPIDropPendingUpdates(r.Context(), botID); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
		return
	}
	writeAPIOK(w, true)
}

// webhookLeaseWait bounds how long setWebhook/deleteWebhook wait for an
// in-flight delivery. A delivery holds the lease for at most one webhook round
// trip (webhookHTTPClient timeout), so this outlasts it with some slack.
var webhookLeaseWait = 20 * time.Second

// acquireWebhookLeaseWaiting takes the webhook lease for a config change,
// waiting out a running delivery instead of failing: Telegram never rejects
// setWebhook/deleteWebhook because an update is being delivered, and bots that
// call deleteWebhook right after a delivery would otherwise keep a webhook and
// get 409 from getUpdates.
func acquireWebhookLeaseWaiting(ctx context.Context, control GatewayWebhookControl, botID int64, owner string) (bool, error) {
	deadline := time.NewTimer(webhookLeaseWait)
	defer deadline.Stop()
	backoff := 25 * time.Millisecond
	for {
		acquired, err := control.AcquireBotAPIWebhookLease(ctx, botID, owner, webhookLeaseTTL)
		if err != nil || acquired {
			return acquired, err
		}
		retry := time.NewTimer(backoff)
		select {
		case <-retry.C:
		case <-deadline.C:
			retry.Stop()
			return false, nil
		case <-ctx.Done():
			retry.Stop()
			return false, ctx.Err()
		}
		if backoff < 500*time.Millisecond {
			backoff *= 2
		}
	}
}

func (h *handler) deleteWebhook(w http.ResponseWriter, r *http.Request, botID int64) {
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	control, ok := h.gateway.(GatewayWebhookControl)
	if !ok {
		writeAPIError(w, http.StatusNotImplemented, "WEBHOOK_UNSUPPORTED")
		return
	}
	leaseOwner := randomBotAPIOwner()
	if _, found, err := control.BotAPIWebhook(r.Context(), botID); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
		return
	} else if found {
		acquired, err := acquireWebhookLeaseWaiting(r.Context(), control, botID, leaseOwner)
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
			return
		}
		if !acquired {
			writeAPIError(w, http.StatusConflict, "CONFLICT: webhook delivery is active")
			return
		}
		defer func() { _ = control.ReleaseBotAPIWebhookLease(context.Background(), botID, leaseOwner) }()
	}
	if err := control.BotAPIDeleteWebhook(r.Context(), botID, apiBool(values["drop_pending_updates"])); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
		return
	}
	writeAPIOK(w, true)
}

func (h *handler) getWebhookInfo(w http.ResponseWriter, r *http.Request, botID int64) {
	pending := 0
	if control, ok := h.gateway.(GatewayUpdateControl); ok {
		var err error
		pending, err = control.BotAPIPendingUpdateCount(r.Context(), botID)
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
			return
		}
	}
	result := map[string]any{"url": "", "has_custom_certificate": false, "pending_update_count": pending}
	if control, ok := h.gateway.(GatewayWebhookControl); ok {
		config, found, err := control.BotAPIWebhook(r.Context(), botID)
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
			return
		}
		if found {
			result["url"] = config.URL
			result["max_connections"] = config.MaxConnections
			if config.AllowedUpdates != nil {
				allowed := make([]string, 0, len(config.AllowedUpdates))
				for _, kind := range config.AllowedUpdates {
					allowed = append(allowed, string(kind))
				}
				result["allowed_updates"] = allowed
			}
			if config.LastErrorDate > 0 {
				result["last_error_date"] = config.LastErrorDate
				result["last_error_message"] = config.LastErrorMessage
			}
		}
	}
	writeAPIOK(w, result)
}

func botAPIUpdateWaitVersion(gateway GatewayService, botID int64) uint64 {
	waiter, ok := gateway.(GatewayUpdateWaiter)
	if !ok {
		return 0
	}
	return waiter.BotAPIUpdateWaitVersion(botID)
}

func waitForBotAPIUpdate(ctx context.Context, gateway GatewayService, botID int64, version uint64, timeout time.Duration) {
	if timeout <= 0 {
		return
	}
	if timeout > botAPILongPollFallback {
		timeout = botAPILongPollFallback
	}
	if waiter, ok := gateway.(GatewayUpdateWaiter); ok {
		waiter.WaitBotAPIUpdate(ctx, botID, version, timeout)
		return
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

func (h *handler) sendMessage(w http.ResponseWriter, r *http.Request, botID int64) {
	if h.gateway == nil {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	chatID, err := strconv.ParseInt(strings.TrimSpace(values["chat_id"]), 10, 64)
	if err != nil || chatID == 0 {
		writeAPIError(w, http.StatusBadRequest, "CHAT_ID_INVALID")
		return
	}
	text, entities, err := botAPIFormattedTextRaw(values["text"], values["parse_mode"], values["entities"], domain.MaxMessageTextLength, true)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	var markup *domain.MessageReplyMarkup
	if raw := strings.TrimSpace(values["reply_markup"]); raw != "" {
		markup, err = replyMarkupFromAPI(json.RawMessage(raw))
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	ephemeral, isEphemeral, err := parseEphemeralSendTarget(values)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if isEphemeral {
		if markup != nil && !markup.IsZero() && markup.Kind() != domain.MessageReplyMarkupInline {
			writeAPIError(w, http.StatusBadRequest, "BUTTON_TYPE_INVALID")
			return
		}
		gateway, ok := h.gateway.(EphemeralGatewayService)
		if !ok {
			writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
			return
		}
		message, err := gateway.BotAPISendEphemeral(r.Context(), domain.BotAPIEphemeralSendInput{
			BotUserID: botID, ChatID: chatID, ReceiverUserID: ephemeral.receiverUserID,
			CallbackQueryID: ephemeral.callbackQueryID, ReplyToEphemeralID: ephemeral.replyToEphemeralID,
			TopMessageID: ephemeral.topMessageID, Kind: "message", Text: text, Entities: entities, ReplyMarkup: markup,
		})
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
			return
		}
		h.writeEphemeralMessage(w, r, botID, message)
		return
	}
	replyTo := apiInt(values["reply_to_message_id"], 0)
	msg, err := h.gateway.BotAPISendMessage(r.Context(), botID, chatID, text, entities, markup, apiBool(values["disable_web_page_preview"]), apiBool(values["disable_notification"]), replyTo)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	users := []domain.User(nil)
	if self, err := h.gateway.BotAPISelf(r.Context(), botID); err == nil && self.ID != 0 {
		users = append(users, self)
	}
	writeAPIOK(w, apiMessage(botID, msg, users))
}

func (h *handler) sendRichMessage(w http.ResponseWriter, r *http.Request, botID int64) {
	if h.gateway == nil {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	chatID, err := strconv.ParseInt(strings.TrimSpace(values["chat_id"]), 10, 64)
	if err != nil || chatID == 0 {
		writeAPIError(w, http.StatusBadRequest, "CHAT_ID_INVALID")
		return
	}
	if strings.TrimSpace(values["business_connection_id"]) != "" {
		writeAPIError(w, http.StatusBadRequest, "BUSINESS_CONNECTION_INVALID")
		return
	}
	if apiInt(values["message_thread_id"], 0) != 0 || apiInt(values["direct_messages_topic_id"], 0) != 0 {
		writeAPIError(w, http.StatusBadRequest, "MESSAGE_THREAD_INVALID")
		return
	}
	if apiBool(values["allow_paid_broadcast"]) || strings.TrimSpace(values["suggested_post_parameters"]) != "" {
		writeAPIError(w, http.StatusBadRequest, "RICH_MESSAGE_OPTION_UNSUPPORTED")
		return
	}
	rich, err := richMessageInputFromAPI(values["rich_message"])
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	var markup *domain.MessageReplyMarkup
	if raw := strings.TrimSpace(values["reply_markup"]); raw != "" {
		markup, err = inlineReplyMarkupFromAPI(json.RawMessage(raw))
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	replyTo, err := richReplyMessageID(values)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	effectID, err := apiInt64(values["message_effect_id"])
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "EFFECT_ID_INVALID")
		return
	}
	msg, err := h.gateway.BotAPISendRichMessage(
		r.Context(), botID, chatID, rich, markup,
		apiBool(values["disable_notification"]), apiBool(values["protect_content"]), replyTo, effectID,
	)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	users := []domain.User(nil)
	if self, err := h.gateway.BotAPISelf(r.Context(), botID); err == nil && self.ID != 0 {
		users = append(users, self)
	}
	writeAPIOK(w, apiMessage(botID, msg, users))
}

func (h *handler) sendMedia(w http.ResponseWriter, r *http.Request, botID int64, kind string) {
	if h.gateway == nil {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return
	}
	values, files, err := requestValuesWithFiles(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	chatID, err := strconv.ParseInt(strings.TrimSpace(values["chat_id"]), 10, 64)
	if err != nil || chatID == 0 {
		writeAPIError(w, http.StatusBadRequest, "CHAT_ID_INVALID")
		return
	}
	caption, entities, err := botAPIFormattedTextRaw(values["caption"], values["parse_mode"], values["caption_entities"], domain.MaxEphemeralCaptionLength, false)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	var markup *domain.MessageReplyMarkup
	if raw := strings.TrimSpace(values["reply_markup"]); raw != "" {
		markup, err = replyMarkupFromAPI(json.RawMessage(raw))
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	var file, secondary domain.BotAPIFileInput
	var ok bool
	if kind == "live_photo" {
		file, ok = botAPIFileInput(botID, values["photo"], files, "photo", values)
		if ok {
			secondary, ok = botAPIFileInput(botID, values["live_photo"], files, "live_photo", values)
		}
	} else {
		file, ok = botAPIFileInput(botID, values[kind], files, kind, values)
	}
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "FILE_ID_INVALID")
		return
	}
	// The official Bot API does not accept HTTP URLs for the video part of a
	// live photo or for video notes. Reject them before either the ordinary or
	// ephemeral send path can fetch the remote resource.
	if (kind == "live_photo" && secondary.RemoteURL != "") || (kind == "video_note" && file.RemoteURL != "") {
		writeAPIError(w, http.StatusBadRequest, "FILE_ID_INVALID")
		return
	}
	ephemeral, isEphemeral, err := parseEphemeralSendTarget(values)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if isEphemeral {
		if markup != nil && !markup.IsZero() && markup.Kind() != domain.MessageReplyMarkupInline {
			writeAPIError(w, http.StatusBadRequest, "BUTTON_TYPE_INVALID")
			return
		}
		gateway, ok := h.gateway.(EphemeralGatewayService)
		if !ok {
			writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
			return
		}
		message, err := gateway.BotAPISendEphemeral(r.Context(), domain.BotAPIEphemeralSendInput{
			BotUserID: botID, ChatID: chatID, ReceiverUserID: ephemeral.receiverUserID,
			CallbackQueryID: ephemeral.callbackQueryID, ReplyToEphemeralID: ephemeral.replyToEphemeralID,
			TopMessageID: ephemeral.topMessageID, Kind: kind, Text: caption, Entities: entities,
			ReplyMarkup: markup, File: file, SecondaryFile: secondary,
		})
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
			return
		}
		h.writeEphemeralMessage(w, r, botID, message)
		return
	}
	locationKey, remoteURL, fileName, mimeType, fileBytes := file.LocationKey, file.RemoteURL, file.FileName, file.MimeType, file.Bytes
	msg, err := h.gateway.BotAPISendMedia(r.Context(), botID, chatID, kind, locationKey, remoteURL, fileName, mimeType, fileBytes, caption, entities, markup, apiBool(values["disable_notification"]), apiInt(values["reply_to_message_id"], 0))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	users := []domain.User(nil)
	if self, err := h.gateway.BotAPISelf(r.Context(), botID); err == nil && self.ID != 0 {
		users = append(users, self)
	}
	writeAPIOK(w, apiMessage(botID, msg, users))
}

func (h *handler) editMessageText(w http.ResponseWriter, r *http.Request, botID int64) {
	if h.gateway == nil {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	rawInlineID := strings.TrimSpace(values["inline_message_id"])
	var chatID int64
	messageID := 0
	if rawInlineID == "" {
		chatID, err = strconv.ParseInt(strings.TrimSpace(values["chat_id"]), 10, 64)
		if err != nil || chatID == 0 {
			writeAPIError(w, http.StatusBadRequest, "CHAT_ID_INVALID")
			return
		}
		messageID = apiInt(values["message_id"], 0)
		if messageID <= 0 {
			writeAPIError(w, http.StatusBadRequest, "MESSAGE_ID_INVALID")
			return
		}
	} else if strings.TrimSpace(values["chat_id"]) != "" || strings.TrimSpace(values["message_id"]) != "" {
		writeAPIError(w, http.StatusBadRequest, "MESSAGE_IDENTIFIER_INVALID")
		return
	}
	rawRich := strings.TrimSpace(values["rich_message"])
	_, textSpecified := values["text"]
	if rawRich != "" && textSpecified {
		writeAPIError(w, http.StatusBadRequest, "RICH_MESSAGE_INVALID")
		return
	}
	var (
		text     string
		entities []domain.MessageEntity
		rich     domain.BotAPIRichMessageInput
	)
	if rawRich != "" {
		rich, err = richMessageInputFromAPI(rawRich)
	} else {
		if !textSpecified {
			writeAPIError(w, http.StatusBadRequest, "MESSAGE_EMPTY")
			return
		}
		text, entities, err = botAPIFormattedTextRaw(values["text"], values["parse_mode"], values["entities"], domain.MaxMessageTextLength, true)
	}
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	var markup *domain.MessageReplyMarkup
	_, setReplyMarkup := values["reply_markup"]
	if raw := strings.TrimSpace(values["reply_markup"]); raw != "" {
		markup, err = inlineReplyMarkupFromAPI(json.RawMessage(raw))
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if rawInlineID != "" {
		inlineID, err := decodeBotAPIInlineMessageID(rawInlineID)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err.Error())
			return
		}
		var ok bool
		if rawRich != "" {
			ok, err = h.gateway.BotAPIEditInlineRichMessage(r.Context(), botID, inlineID, rich, setReplyMarkup, markup)
		} else {
			ok, err = h.gateway.BotAPIEditInlineMessageText(r.Context(), botID, inlineID, text, entities, setReplyMarkup, markup, apiBool(values["disable_web_page_preview"]))
		}
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
			return
		}
		writeAPIOK(w, ok)
		return
	}
	var msg domain.Message
	if rawRich != "" {
		msg, err = h.gateway.BotAPIEditRichMessage(r.Context(), botID, chatID, messageID, rich, setReplyMarkup, markup)
	} else {
		msg, err = h.gateway.BotAPIEditMessageText(r.Context(), botID, chatID, messageID, text, entities, setReplyMarkup, markup, apiBool(values["disable_web_page_preview"]))
	}
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	users := []domain.User(nil)
	if self, err := h.gateway.BotAPISelf(r.Context(), botID); err == nil && self.ID != 0 {
		users = append(users, self)
	}
	writeAPIOK(w, apiMessage(botID, msg, users))
}

func (h *handler) deleteMessage(w http.ResponseWriter, r *http.Request, botID int64) {
	if h.gateway == nil {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	chatID, err := strconv.ParseInt(strings.TrimSpace(values["chat_id"]), 10, 64)
	if err != nil || chatID == 0 {
		writeAPIError(w, http.StatusBadRequest, "CHAT_ID_INVALID")
		return
	}
	messageID := apiInt(values["message_id"], 0)
	if messageID <= 0 {
		writeAPIError(w, http.StatusBadRequest, "MESSAGE_ID_INVALID")
		return
	}
	ok, err := h.gateway.BotAPIDeleteMessage(r.Context(), botID, chatID, messageID)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, ok)
}

// answerPreCheckoutQuery implements the Bot API answerPreCheckoutQuery. It is the
// only thing that opens the payment gate: the payer waits up to 10 seconds for it.
func (h *handler) answerPreCheckoutQuery(w http.ResponseWriter, r *http.Request, botID int64) {
	if h.gateway == nil {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	queryID := strings.TrimSpace(values["pre_checkout_query_id"])
	if queryID == "" {
		writeAPIError(w, http.StatusBadRequest, "QUERY_ID_INVALID")
		return
	}
	ok, err := h.gateway.BotAPIAnswerPreCheckoutQuery(r.Context(), botID, queryID,
		apiBool(values["ok"]), values["error_message"])
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, ok)
}

func (h *handler) answerCallbackQuery(w http.ResponseWriter, r *http.Request, botID int64) {
	if h.gateway == nil {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	queryID := strings.TrimSpace(values["callback_query_id"])
	if queryID == "" {
		writeAPIError(w, http.StatusBadRequest, "QUERY_ID_INVALID")
		return
	}
	ok, err := h.gateway.BotAPIAnswerCallbackQuery(r.Context(), botID, queryID, values["text"], values["url"], apiBool(values["show_alert"]), apiInt(values["cache_time"], 0))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, ok)
}

func (h *handler) getFile(w http.ResponseWriter, r *http.Request, botID int64) {
	if h.gateway == nil {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	fileID := strings.TrimSpace(values["file_id"])
	locationKey, ok := decodeBotAPIFileID(fileID, botID)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "FILE_ID_INVALID")
		return
	}
	chunk, found, err := h.gateway.BotAPIGetFile(r.Context(), botID, locationKey, 0, 1)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
		return
	}
	if !found {
		writeAPIError(w, http.StatusBadRequest, "FILE_ID_INVALID")
		return
	}
	writeAPIOK(w, map[string]any{
		"file_id":        fileID,
		"file_unique_id": botAPIFileUniqueID(locationKey),
		"file_size":      chunk.Total,
		"file_path":      fileID,
	})
}

func (h *handler) downloadFile(w http.ResponseWriter, r *http.Request) {
	if h.gateway == nil {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return
	}
	token, fileID, ok := splitFilePath(r.URL.Path)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "FILE_NOT_FOUND")
		return
	}
	botID, ok := h.authenticate(r.Context(), token)
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "ACCESS_TOKEN_INVALID")
		return
	}
	if banned, err := h.botBanned(r.Context(), botID, "getfile"); err != nil {
		h.logger.Error("bot api freeze lookup failed", zap.Int64("bot_id", botID), zap.Error(err))
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
		return
	} else if banned {
		writeAPIError(w, http.StatusUnauthorized, "BOT_BANNED")
		return
	}
	locationKey, ok := decodeBotAPIFileID(fileID, botID)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "FILE_ID_INVALID")
		return
	}
	var offset int64
	for {
		chunk, found, err := h.gateway.BotAPIGetFile(r.Context(), botID, locationKey, offset, 1<<20)
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
			return
		}
		if !found {
			writeAPIError(w, http.StatusBadRequest, "FILE_ID_INVALID")
			return
		}
		if offset == 0 {
			if chunk.MimeType != "" {
				w.Header().Set("Content-Type", chunk.MimeType)
			}
			// Downloads are user-uploaded bytes served from the Bot API origin;
			// never let an uploaded HTML/SVG document render inline as an active
			// document on this host (another service port shares the cookie scope).
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Content-Disposition", "attachment")
			if chunk.Total > 0 {
				w.Header().Set("Content-Length", strconv.FormatInt(chunk.Total, 10))
			}
		}
		if len(chunk.Bytes) == 0 {
			return
		}
		if _, err := w.Write(chunk.Bytes); err != nil {
			return
		}
		offset += int64(len(chunk.Bytes))
		if chunk.Total == 0 || offset >= chunk.Total {
			return
		}
	}
}

func (h *handler) setWebhook(w http.ResponseWriter, r *http.Request, botID int64) {
	values, files, err := requestValuesWithFiles(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	control, ok := h.gateway.(GatewayWebhookControl)
	if !ok {
		writeAPIError(w, http.StatusNotImplemented, "WEBHOOK_UNSUPPORTED")
		return
	}
	rawURL := strings.TrimSpace(values["url"])
	if rawURL == "" {
		if err := control.BotAPIDeleteWebhook(r.Context(), botID, apiBool(values["drop_pending_updates"])); err != nil {
			writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
			return
		}
		writeAPIOK(w, true)
		return
	}
	if err := validateWebhookURL(rawURL); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(values["certificate"]) != "" || len(files) != 0 {
		writeAPIError(w, http.StatusBadRequest, "CERTIFICATE_PINNING_UNSUPPORTED")
		return
	}
	if strings.TrimSpace(values["ip_address"]) != "" {
		writeAPIError(w, http.StatusBadRequest, "IP_ADDRESS_UNSUPPORTED")
		return
	}
	secret := strings.TrimSpace(values["secret_token"])
	if !validWebhookSecret(secret) {
		writeAPIError(w, http.StatusBadRequest, "SECRET_TOKEN_INVALID")
		return
	}
	maxConnections := apiInt(values["max_connections"], 40)
	if maxConnections < 1 || maxConnections > 100 {
		writeAPIError(w, http.StatusBadRequest, "MAX_CONNECTIONS_INVALID")
		return
	}
	var allowed []domain.BotAPIUpdateKind
	_, allowedUpdatesSet := values["allowed_updates"]
	if raw, present := values["allowed_updates"]; present {
		allowed, err = parseAllowedUpdates(raw)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err.Error())
			return
		}
		if len(allowed) == 0 {
			allowed = nil
		}
	}
	if !h.polls.acquire(botID) {
		writeAPIError(w, http.StatusConflict, "CONFLICT: another getUpdates request is active")
		return
	}
	defer h.polls.release(botID)
	if leases, ok := h.gateway.(GatewayPollLease); ok {
		owner := randomBotAPIOwner()
		acquired, err := leases.AcquireBotAPIPollLease(r.Context(), botID, owner, 30*time.Second)
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
			return
		}
		if !acquired {
			writeAPIError(w, http.StatusConflict, "CONFLICT: another getUpdates request is active")
			return
		}
		defer func() {
			releaseCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = leases.ReleaseBotAPIPollLease(releaseCtx, botID, owner)
		}()
	}
	webhookOwner := randomBotAPIOwner()
	if _, found, err := control.BotAPIWebhook(r.Context(), botID); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
		return
	} else if found {
		acquired, err := acquireWebhookLeaseWaiting(r.Context(), control, botID, webhookOwner)
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
			return
		}
		if !acquired {
			writeAPIError(w, http.StatusConflict, "CONFLICT: webhook delivery is active")
			return
		}
		defer func() { _ = control.ReleaseBotAPIWebhookLease(context.Background(), botID, webhookOwner) }()
	}
	if err := control.BotAPISetWebhook(r.Context(), domain.BotAPIWebhook{
		BotUserID: botID, URL: rawURL, SecretToken: secret,
		MaxConnections: maxConnections, AllowedUpdates: allowed, AllowedUpdatesSet: allowedUpdatesSet,
	}, apiBool(values["drop_pending_updates"])); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
		return
	}
	writeAPIOK(w, true)
}

func validateWebhookURL(raw string) error {
	if len(raw) > 2048 {
		return errors.New("WEBHOOK_URL_INVALID")
	}
	u, err := neturl.ParseRequestURI(raw)
	if err != nil {
		return errors.New("WEBHOOK_URL_INVALID")
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return errors.New("WEBHOOK_URL_INVALID")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return errors.New("WEBHOOK_URL_INVALID")
		}
	}
	return nil
}

func validWebhookSecret(secret string) bool {
	if secret == "" {
		return true
	}
	if len(secret) > 256 {
		return false
	}
	for _, r := range secret {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func (h *handler) authenticate(ctx context.Context, token string) (int64, bool) {
	if h.bots == nil {
		return 0, false
	}
	botID, secret, ok := domain.ParseBotToken(token)
	if !ok {
		return 0, false
	}
	profile, found, err := h.bots.BotInfo(ctx, botID)
	if err != nil || !found || profile.TokenSecret == "" {
		return 0, false
	}
	expected := sha256.Sum256([]byte(profile.TokenSecret))
	presented := sha256.Sum256([]byte(secret))
	if subtle.ConstantTimeCompare(expected[:], presented[:]) != 1 {
		return 0, false
	}
	return botID, true
}

func (h *handler) setChatMenuButton(w http.ResponseWriter, r *http.Request, botID int64) {
	if h.bots == nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	button, err := menuButtonFromAPI(values["menu_button"])
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BUTTON_INVALID")
		return
	}
	chatID, hasChatID, err := botAPICommandMenuChatID(values)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if hasChatID {
		_, err = h.bots.SetBotMenuButtonForUser(r.Context(), botID, chatID, button)
	} else {
		_, err = h.bots.SetBotMenuButton(r.Context(), botID, button)
	}
	if err != nil {
		if errors.Is(err, domain.ErrBotMenuButtonUserInvalid) {
			writeAPIError(w, http.StatusBadRequest, "CHAT_ID_INVALID")
			return
		}
		writeAPIError(w, http.StatusBadRequest, "BUTTON_INVALID")
		return
	}
	writeAPIOK(w, true)
}

func (h *handler) getChatMenuButton(w http.ResponseWriter, r *http.Request, botID int64) {
	if h.bots == nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	chatID, hasChatID, err := botAPICommandMenuChatID(values)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	var button domain.BotMenuButton
	if hasChatID {
		button, err = h.bots.GetBotMenuButtonForUser(r.Context(), botID, chatID)
	} else {
		button, err = h.bots.GetBotMenuButton(r.Context(), botID)
	}
	if err != nil {
		switch {
		case errors.Is(err, domain.ErrBotMenuButtonUserInvalid):
			writeAPIError(w, http.StatusBadRequest, "CHAT_ID_INVALID")
		case errors.Is(err, domain.ErrBotNotFound):
			writeAPIError(w, http.StatusBadRequest, "BOT_INVALID")
		default:
			writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
		}
		return
	}
	writeAPIOK(w, apiMenuButton(button))
}

func (h *handler) setUserEmojiStatus(w http.ResponseWriter, r *http.Request, botID int64) {
	if h.bots == nil || h.users == nil {
		writeAPIError(w, http.StatusNotImplemented, "BLOCKED_USER_EMOJI_STATUS_SERVICE_MISSING")
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	userID, err := strconv.ParseInt(values["user_id"], 10, 64)
	if err != nil || userID <= 0 {
		writeAPIError(w, http.StatusBadRequest, "USER_ID_INVALID")
		return
	}
	allowed, err := h.bots.BotEmojiStatusPermission(r.Context(), botID, userID)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
		return
	}
	if !allowed {
		writeAPIError(w, http.StatusForbidden, "USER_PERMISSION_DENIED")
		return
	}
	var documentID int64
	if raw := strings.TrimSpace(values["emoji_status_custom_emoji_id"]); raw != "" {
		documentID, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || documentID < 0 {
			writeAPIError(w, http.StatusBadRequest, "EMOJI_STATUS_INVALID")
			return
		}
	}
	var until int
	if raw := strings.TrimSpace(values["emoji_status_expiration_date"]); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			writeAPIError(w, http.StatusBadRequest, "EMOJI_STATUS_INVALID")
			return
		}
		until = n
	}
	if _, err := h.users.UpdateEmojiStatus(r.Context(), userID, domain.UserEmojiStatus{DocumentID: documentID, Until: until}); err != nil {
		if errors.Is(err, domain.ErrPremiumRequired) {
			writeAPIError(w, http.StatusBadRequest, "PREMIUM_ACCOUNT_REQUIRED")
			return
		}
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
		return
	}
	writeAPIOK(w, true)
}

func (h *handler) answerWebAppQuery(w http.ResponseWriter, r *http.Request, botID int64) {
	if h.webapps == nil {
		writeAPIError(w, http.StatusNotImplemented, "BLOCKED_WEBAPP_QUERY_SERVICE_MISSING")
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	queryID := strings.TrimSpace(values["web_app_query_id"])
	if queryID == "" {
		writeAPIError(w, http.StatusBadRequest, "QUERY_ID_INVALID")
		return
	}
	result, err := inlineResultFromAPI(values["result"])
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	inlineID, err := h.webapps.AnswerWebAppQueryFromBotAPI(r.Context(), botID, queryID, result)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	resp := map[string]any{}
	if inlineID != "" {
		resp["inline_message_id"] = inlineID
	}
	writeAPIOK(w, resp)
}

func (h *handler) savePreparedInlineMessage(w http.ResponseWriter, r *http.Request, botID int64) {
	if h.webapps == nil {
		writeAPIError(w, http.StatusNotImplemented, "BLOCKED_PREPARED_INLINE_SERVICE_MISSING")
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	userID, err := strconv.ParseInt(values["user_id"], 10, 64)
	if err != nil || userID <= 0 {
		writeAPIError(w, http.StatusBadRequest, "USER_ID_INVALID")
		return
	}
	result, err := inlineResultFromAPI(values["result"])
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	peerTypes := preparedPeerTypesFromAPI(values)
	id, expireDate, err := h.webapps.SavePreparedInlineMessageFromBotAPI(r.Context(), botID, userID, result, peerTypes)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, map[string]any{"id": id, "expiration_date": expireDate})
}

func requestValues(r *http.Request) (map[string]string, error) {
	values, _, err := requestValuesWithFiles(r)
	return values, err
}

func requestValuesWithFiles(r *http.Request) (map[string]string, map[string]uploadedFile, error) {
	out := map[string]string{}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var body map[string]any
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
			return nil, nil, err
		}
		for k, v := range body {
			switch x := v.(type) {
			case string:
				out[k] = x
			default:
				b, _ := json.Marshal(x)
				out[k] = string(b)
			}
		}
		if _, nested := out["menu_button"]; !nested {
			if _, direct := body["type"]; direct {
				b, _ := json.Marshal(body)
				out["menu_button"] = string(b)
			}
		}
		return out, nil, nil
	}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		select {
		case botAPIMultipartSem <- struct{}{}:
			defer func() { <-botAPIMultipartSem }()
		case <-r.Context().Done():
			return nil, nil, r.Context().Err()
		}
		if err := r.ParseMultipartForm(maxBotAPIUploadBytes); err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "request body too large") {
				return nil, nil, errors.New("FILE_TOO_BIG")
			}
			return nil, nil, errors.New("FILE_ID_INVALID")
		}
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		for k, v := range r.MultipartForm.Value {
			if len(v) > 0 {
				out[k] = v[0]
			}
		}
		files := map[string]uploadedFile{}
		for field, headers := range r.MultipartForm.File {
			if len(headers) == 0 {
				continue
			}
			header := headers[0]
			file, err := header.Open()
			if err != nil {
				return nil, nil, errors.New("FILE_ID_INVALID")
			}
			data, readErr := io.ReadAll(io.LimitReader(file, maxBotAPIUploadBytes+1))
			closeErr := file.Close()
			if readErr != nil {
				return nil, nil, errors.New("FILE_ID_INVALID")
			}
			if closeErr != nil {
				return nil, nil, errors.New("FILE_ID_INVALID")
			}
			if len(data) > maxBotAPIUploadBytes {
				return nil, nil, errors.New("FILE_TOO_BIG")
			}
			files[field] = uploadedFile{
				Name:     header.Filename,
				MimeType: header.Header.Get("Content-Type"),
				Bytes:    data,
			}
		}
		return out, files, nil
	}
	if err := r.ParseForm(); err != nil {
		return nil, nil, err
	}
	for k, v := range r.Form {
		if len(v) > 0 {
			out[k] = v[0]
		}
	}
	return out, nil, nil
}

func mediaInput(botID int64, raw string, files map[string]uploadedFile, defaultField string) (locationKey, remoteURL, fileName, mimeType string, fileBytes []byte, ok bool) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "attach://") {
		field := strings.TrimPrefix(raw, "attach://")
		if file, found := files[field]; found && len(file.Bytes) > 0 {
			return "", "", file.Name, file.MimeType, file.Bytes, true
		}
		return "", "", "", "", nil, false
	}
	if file, found := files[defaultField]; found && len(file.Bytes) > 0 {
		return "", "", file.Name, file.MimeType, file.Bytes, true
	}
	if strings.HasPrefix(strings.ToLower(raw), "http://") || strings.HasPrefix(strings.ToLower(raw), "https://") {
		return "", raw, "", "", nil, true
	}
	if key, decoded := decodeBotAPIFileID(raw, botID); decoded {
		return key, "", "", "", nil, true
	}
	return "", "", "", "", nil, false
}

func menuButtonFromAPI(raw string) (domain.BotMenuButton, error) {
	if strings.TrimSpace(raw) == "" {
		return domain.BotMenuButton{Type: domain.BotMenuButtonDefault}, nil
	}
	var payload struct {
		Type   string `json:"type"`
		Text   string `json:"text"`
		WebApp struct {
			URL string `json:"url"`
		} `json:"web_app"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return domain.BotMenuButton{}, err
	}
	switch payload.Type {
	case "default":
		return domain.BotMenuButton{Type: domain.BotMenuButtonDefault}, nil
	case "commands":
		return domain.BotMenuButton{Type: domain.BotMenuButtonCommands}, nil
	case "web_app":
		text := strings.TrimSpace(payload.Text)
		rawURL := strings.TrimSpace(payload.WebApp.URL)
		if text == "" || utf8.RuneCountInString(text) > domain.MaxBotMenuButtonTextLen ||
			rawURL == "" || len(rawURL) > domain.MaxBotMenuButtonURLLen {
			return domain.BotMenuButton{}, fmt.Errorf("invalid web app menu button")
		}
		u, err := neturl.Parse(rawURL)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return domain.BotMenuButton{}, fmt.Errorf("invalid web app menu button url")
		}
		return domain.BotMenuButton{Type: domain.BotMenuButtonWebView, Text: text, URL: rawURL}, nil
	default:
		return domain.BotMenuButton{}, fmt.Errorf("unknown menu button type")
	}
}

func apiMenuButton(button domain.BotMenuButton) map[string]any {
	switch button.Type {
	case domain.BotMenuButtonCommands:
		return map[string]any{"type": "commands"}
	case domain.BotMenuButtonWebView:
		return map[string]any{
			"type": "web_app",
			"text": button.Text,
			"web_app": map[string]any{
				"url": button.URL,
			},
		}
	default:
		return map[string]any{"type": "default"}
	}
}

func writeAPIOK(w http.ResponseWriter, result any) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": result})
}

func writeAPIError(w http.ResponseWriter, status int, description string) {
	writeJSON(w, status, map[string]any{"ok": false, "error_code": status, "description": description})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func apiErrorDescription(err error) string {
	if err == nil {
		return ""
	}
	text := strings.ToUpper(err.Error())
	for _, marker := range []string{
		"QUERY_ID_INVALID",
		"USER_ID_INVALID",
		"RESULT_ID_INVALID",
		"RESULT_ID_EMPTY",
		"RESULT_TYPE_INVALID",
		"MESSAGE_EMPTY",
		"MESSAGE_TOO_LONG",
		"MESSAGE_CONTENT_BLOCKED",
		"RICH_MESSAGE_INVALID",
		"RICH_MESSAGE_TOO_LONG",
		"RICH_MESSAGE_DATE_INVALID",
		"RICH_MESSAGE_BLOCKS_UNSUPPORTED",
		"RICH_MESSAGE_MEDIA_UNSUPPORTED",
		"RICH_MESSAGE_OPTION_UNSUPPORTED",
		"WEBPAGE_MEDIA_EMPTY",
		"EFFECT_ID_INVALID",
		"VALUE_INVALID",
		"BUTTON_INVALID",
		"BUTTON_DATA_INVALID",
		"BUTTON_URL_INVALID",
		"BOT_INVALID",
		"CHAT_ID_INVALID",
		"CHAT_FORBIDDEN",
		"ENTITY_INVALID",
		"ENTITIES_TOO_LONG",
		"ENTITY_BOUNDS_INVALID",
		"ENTITY_TYPE_UNSUPPORTED",
		"FILE_ID_INVALID",
		"FILE_TOO_BIG",
		"MEDIA_INVALID",
		"USER_BOT_REQUIRED",
		"QUERY_ID_INVALID",
		"MESSAGE_THREAD_ID_INVALID",
		"MESSAGE_HAS_NO_CAPTION",
		"MESSAGE_AUTHOR_REQUIRED",
		"REACTIONS_TOO_MANY",
		"REACTION_INVALID",
		"PREMIUM_ACCOUNT_REQUIRED",
		"ACTION_INVALID",
		"MESSAGE_ID_INVALID",
		"MESSAGE_NOT_MODIFIED",
		"BOT_COMMAND_INVALID",
		"EPHEMERAL_MESSAGE_ID_INVALID",
		"EPHEMERAL_ACTION_EXPIRED",
		"CHAT_WRITE_FORBIDDEN",
		"CHAT_ADMIN_REQUIRED",
		"CHAT_RESTRICTED",
		"USER_BANNED_IN_CHANNEL",
		"CHAT_TITLE_INVALID",
		"CHAT_DESCRIPTION_INVALID",
		"RIGHTS_INVALID",
		"CHAT_FORWARDS_RESTRICTED",
		"POLL_INVALID",
		"POLL_CLOSED",
		"POLL_NOT_PUBLIC",
		"OPTION_INVALID",
		"REVOTE_NOT_ALLOWED",
		"CHAT_PUBLIC_REQUIRED",
		"CHAT_DISCUSSION_UNALLOWED",
		"RIGHT_FORBIDDEN",
		"PERMISSIONS_INVALID",
		"USER_NOT_PARTICIPANT",
		"CHAT_NOT_MODIFIED",
		"REPLY_MESSAGE_ID_INVALID",
		"WEBHOOK_NOT_IMPLEMENTED",
		"MONTH_COUNT_INVALID",
		"STAR_COUNT_INVALID",
		"GIFT_NOT_AVAILABLE",
		"GIFT_UPGRADE_UNAVAILABLE",
		"STAR_GIFT_UNAVAILABLE",
		"IDEMPOTENCY_KEY_INVALID",
		"BALANCE_TOO_LOW",
		"PREMIUM_GIFT_SELF_INVALID",
		"PREMIUM_GIFT_CODE_INVALID",
		"PAYMENT_FORM_INVALID",
		"INVOICE_INVALID",
		"INVOICE_ALREADY_EXISTS",
		"INVOICE_ALREADY_PAID",
		"INVOICE_REFUNDED",
		"INVOICE_AMOUNT_INVALID",
		"CURRENCY_INVALID",
		"AMOUNT_INVALID",
		"TITLE_INVALID",
		"DESCRIPTION_INVALID",
		"PAYLOAD_INVALID",
		"CHARGE_ID_INVALID",
		"CHARGE_ID_NOT_FOUND",
	} {
		if strings.Contains(text, marker) {
			return marker
		}
	}
	return "BAD_REQUEST"
}

func randomNonZeroInt64() int64 {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return time.Now().UnixNano()
	}
	v := int64(binary.LittleEndian.Uint64(b[:]) & 0x7fffffffffffffff)
	if v == 0 {
		return time.Now().UnixNano()
	}
	return v
}
