package botapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"telesrv/internal/domain"
)

// ReactionGatewayService exposes Bot API setMessageReaction to the HTTP
// gateway. The production Router implements it over messages.sendReaction.
type ReactionGatewayService interface {
	BotAPISetMessageReaction(ctx context.Context, botID, chatID int64, messageID int, reactions []domain.MessageReaction, big bool) error
}

type apiReaction struct {
	Type          string `json:"type"`
	Emoji         string `json:"emoji"`
	CustomEmojiID string `json:"custom_emoji_id"`
}

func (h *handler) setMessageReaction(w http.ResponseWriter, r *http.Request, botID int64) {
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	if strings.TrimSpace(values["business_connection_id"]) != "" {
		writeAPIError(w, http.StatusBadRequest, "BUSINESS_CONNECTION_INVALID")
		return
	}
	chatID, ok := parsePositiveOrNegativeID(values["chat_id"])
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "CHAT_ID_INVALID")
		return
	}
	messageID := apiInt(values["message_id"], 0)
	if messageID <= 0 {
		writeAPIError(w, http.StatusBadRequest, "MESSAGE_ID_INVALID")
		return
	}
	var reactions []domain.MessageReaction
	if raw := strings.TrimSpace(values["reaction"]); raw != "" {
		var entries []apiReaction
		if err := json.Unmarshal([]byte(raw), &entries); err != nil {
			writeAPIError(w, http.StatusBadRequest, "REACTION_INVALID")
			return
		}
		reactions = make([]domain.MessageReaction, 0, len(entries))
		for _, entry := range entries {
			switch strings.ToLower(strings.TrimSpace(entry.Type)) {
			case "emoji":
				emoji := strings.TrimSpace(entry.Emoji)
				if emoji == "" || utf8.RuneCountInString(emoji) > domain.MaxChannelReactionEmoticonLength {
					writeAPIError(w, http.StatusBadRequest, "REACTION_INVALID")
					return
				}
				reactions = append(reactions, domain.MessageReaction{Type: domain.MessageReactionEmoji, Emoticon: emoji})
			case "custom_emoji":
				id, err := strconv.ParseInt(strings.TrimSpace(entry.CustomEmojiID), 10, 64)
				if err != nil || id <= 0 {
					writeAPIError(w, http.StatusBadRequest, "REACTION_INVALID")
					return
				}
				reactions = append(reactions, domain.MessageReaction{Type: domain.MessageReactionCustomEmoji, DocumentID: id})
			default:
				// Paid reactions are not sendable through the bot reaction path.
				writeAPIError(w, http.StatusBadRequest, "REACTION_INVALID")
				return
			}
		}
	}
	gateway, ok := h.gateway.(ReactionGatewayService)
	if !ok {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return
	}
	if err := gateway.BotAPISetMessageReaction(r.Context(), botID, chatID, messageID, reactions, apiBool(values["is_big"])); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}
