package botapi

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"

	"telesrv/internal/domain"
)

// InlineEditGatewayService exposes inline-message caption/keyboard edits to the
// HTTP Bot API. The production Router implements it over the same
// messages.editInlineBotMessage path as the MTProto clients.
type InlineEditGatewayService interface {
	BotAPIEditInlineMessageCaption(ctx context.Context, botID int64, inlineMessageID domain.BotInlineMessageID, caption string, entities []domain.MessageEntity, setReplyMarkup bool, markup *domain.MessageReplyMarkup) (bool, error)
	BotAPIEditInlineMessageReplyMarkup(ctx context.Context, botID int64, inlineMessageID domain.BotInlineMessageID, markup *domain.MessageReplyMarkup) (bool, error)
}

// MediaEditGatewayService exposes media and live-location edits to the HTTP Bot
// API. It is optional; the production Router implements it over the same
// private/channel edit path as editMessageText.
type MediaEditGatewayService interface {
	BotAPIEditMessageMedia(ctx context.Context, botID, chatID int64, messageID int, kind string, file domain.BotAPIFileInput, caption string, entities []domain.MessageEntity, setReplyMarkup bool, markup *domain.MessageReplyMarkup) (domain.Message, error)
	BotAPIEditMessageLiveLocation(ctx context.Context, botID, chatID int64, messageID int, lat, long, horizontalAccuracy float64, heading, proximityRadius int, setReplyMarkup bool, markup *domain.MessageReplyMarkup) (domain.Message, error)
	BotAPIStopMessageLiveLocation(ctx context.Context, botID, chatID int64, messageID int, setReplyMarkup bool, markup *domain.MessageReplyMarkup) (domain.Message, error)
}

// InlineMediaEditGatewayService exposes media and live-location edits for an
// inline message addressed by inline_message_id. The production Router edits
// the same private/channel inline message as messages.editInlineBotMessage.
type InlineMediaEditGatewayService interface {
	BotAPIEditInlineMessageMedia(ctx context.Context, botID int64, inlineMessageID domain.BotInlineMessageID, kind string, file domain.BotAPIFileInput, caption string, entities []domain.MessageEntity, setReplyMarkup bool, markup *domain.MessageReplyMarkup) (bool, error)
	BotAPIEditInlineMessageLiveLocation(ctx context.Context, botID int64, inlineMessageID domain.BotInlineMessageID, lat, long, horizontalAccuracy float64, heading, proximityRadius int, setReplyMarkup bool, markup *domain.MessageReplyMarkup) (bool, error)
	BotAPIStopInlineMessageLiveLocation(ctx context.Context, botID int64, inlineMessageID domain.BotInlineMessageID, setReplyMarkup bool, markup *domain.MessageReplyMarkup) (bool, error)
}

type apiEditMediaEntry struct {
	Type            string          `json:"type"`
	Media           string          `json:"media"`
	Caption         string          `json:"caption"`
	ParseMode       string          `json:"parse_mode"`
	CaptionEntities json.RawMessage `json:"caption_entities"`
	Width           int             `json:"width"`
	Height          int             `json:"height"`
	Duration        int             `json:"duration"`
	Title           string          `json:"title"`
	Performer       string          `json:"performer"`
	Emoji           string          `json:"emoji"`
}

func (h *handler) editMessageMedia(w http.ResponseWriter, r *http.Request, botID int64) {
	values, files, err := requestValuesWithFiles(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	inline, isInline, inlineOK := inlineEditTarget(w, values)
	if isInline && !inlineOK {
		return
	}
	var chatID int64
	var messageID int
	if !isInline {
		if strings.TrimSpace(values["business_connection_id"]) != "" {
			writeAPIError(w, http.StatusBadRequest, "BUSINESS_CONNECTION_INVALID")
			return
		}
		var ok bool
		chatID, ok = parsePositiveOrNegativeID(values["chat_id"])
		if !ok {
			writeAPIError(w, http.StatusBadRequest, "CHAT_ID_INVALID")
			return
		}
		messageID = apiInt(values["message_id"], 0)
		if messageID <= 0 {
			writeAPIError(w, http.StatusBadRequest, "MESSAGE_ID_INVALID")
			return
		}
	}
	var entry apiEditMediaEntry
	if err := json.Unmarshal([]byte(values["media"]), &entry); err != nil {
		writeAPIError(w, http.StatusBadRequest, "MEDIA_INVALID")
		return
	}
	kind, ok := botAPIMediaGroupKind(entry.Type)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "MEDIA_INVALID")
		return
	}
	file, ok := botAPIFileInput(botID, entry.Media, files, "", values)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "FILE_ID_INVALID")
		return
	}
	file.Width, file.Height, file.Duration = entry.Width, entry.Height, entry.Duration
	file.Title, file.Performer, file.Emoji = entry.Title, entry.Performer, entry.Emoji
	caption, entities, err := botAPIFormattedTextRaw(entry.Caption, entry.ParseMode, string(entry.CaptionEntities), domain.MaxEphemeralCaptionLength, false)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	markup, setMarkup, err := optionalInlineReplyMarkup(values)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if isInline {
		gateway, ok := h.gateway.(InlineMediaEditGatewayService)
		if !ok {
			writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
			return
		}
		changed, err := gateway.BotAPIEditInlineMessageMedia(r.Context(), botID, inline, kind, file, caption, entities, setMarkup, markup)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
			return
		}
		writeAPIOK(w, changed)
		return
	}
	gateway, ok := h.gateway.(MediaEditGatewayService)
	if !ok {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return
	}
	msg, err := gateway.BotAPIEditMessageMedia(r.Context(), botID, chatID, messageID, kind, file, caption, entities, setMarkup, markup)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	h.writeEditedMessage(w, r, botID, msg)
}

func (h *handler) editMessageLiveLocation(w http.ResponseWriter, r *http.Request, botID int64) {
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	inline, isInline, inlineOK := inlineEditTarget(w, values)
	if isInline && !inlineOK {
		return
	}
	var chatID int64
	var messageID int
	if !isInline {
		var ok bool
		chatID, messageID, ok = messageActionTarget(w, values)
		if !ok {
			return
		}
	}
	lat, ok := botAPIFloat(values["latitude"])
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "MEDIA_INVALID")
		return
	}
	long, ok := botAPIFloat(values["longitude"])
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "MEDIA_INVALID")
		return
	}
	var accuracy float64
	if raw := strings.TrimSpace(values["horizontal_accuracy"]); raw != "" {
		accuracy, ok = botAPIFloat(raw)
		if !ok || accuracy < 0 || accuracy > 1500 {
			writeAPIError(w, http.StatusBadRequest, "MEDIA_INVALID")
			return
		}
	}
	heading, err := botAPIOptionalIntValue(values["heading"])
	if err != nil || heading < 0 || heading > 360 {
		writeAPIError(w, http.StatusBadRequest, "MEDIA_INVALID")
		return
	}
	proximityRadius, err := botAPIOptionalIntValue(values["proximity_alert_radius"])
	if err != nil || proximityRadius < 0 || proximityRadius > 100000 {
		writeAPIError(w, http.StatusBadRequest, "MEDIA_INVALID")
		return
	}
	markup, setMarkup, err := optionalInlineReplyMarkup(values)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if isInline {
		gateway, ok := h.gateway.(InlineMediaEditGatewayService)
		if !ok {
			writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
			return
		}
		changed, err := gateway.BotAPIEditInlineMessageLiveLocation(r.Context(), botID, inline, lat, long, accuracy, heading, proximityRadius, setMarkup, markup)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
			return
		}
		writeAPIOK(w, changed)
		return
	}
	gateway, ok := h.gateway.(MediaEditGatewayService)
	if !ok {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return
	}
	msg, err := gateway.BotAPIEditMessageLiveLocation(r.Context(), botID, chatID, messageID, lat, long, accuracy, heading, proximityRadius, setMarkup, markup)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	h.writeEditedMessage(w, r, botID, msg)
}

func (h *handler) stopMessageLiveLocation(w http.ResponseWriter, r *http.Request, botID int64) {
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	inline, isInline, inlineOK := inlineEditTarget(w, values)
	if isInline && !inlineOK {
		return
	}
	var chatID int64
	var messageID int
	if !isInline {
		var ok bool
		chatID, messageID, ok = messageActionTarget(w, values)
		if !ok {
			return
		}
	}
	markup, setMarkup, err := optionalInlineReplyMarkup(values)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if isInline {
		gateway, ok := h.gateway.(InlineMediaEditGatewayService)
		if !ok {
			writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
			return
		}
		changed, err := gateway.BotAPIStopInlineMessageLiveLocation(r.Context(), botID, inline, setMarkup, markup)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
			return
		}
		writeAPIOK(w, changed)
		return
	}
	gateway, ok := h.gateway.(MediaEditGatewayService)
	if !ok {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return
	}
	msg, err := gateway.BotAPIStopMessageLiveLocation(r.Context(), botID, chatID, messageID, setMarkup, markup)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	h.writeEditedMessage(w, r, botID, msg)
}

func botAPIFloat(raw string) (float64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

// botAPIOptionalIntValue parses an optional integer field, reporting malformed
// values instead of silently defaulting to zero (which would bypass range
// checks).
func botAPIOptionalIntValue(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	return strconv.Atoi(raw)
}
