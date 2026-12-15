package botapi

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"telesrv/internal/domain"
)

// ForumTopicGatewayService exposes forum topic management to the HTTP Bot API.
// It is optional; the production Router implements it over the same
// channels/messages forum-topic state machine as the MTProto messages.* methods.
type ForumTopicGatewayService interface {
	BotAPICreateForumTopic(ctx context.Context, botID, chatID int64, name string, iconColor int, iconEmojiID int64) (domain.ChannelForumTopic, error)
	BotAPIEditForumTopic(ctx context.Context, botID, chatID int64, topicID int, title *string, iconEmojiID *int64) (domain.ChannelForumTopic, error)
	BotAPISetForumTopicState(ctx context.Context, botID, chatID int64, topicID int, closed, hidden *bool) (domain.ChannelForumTopic, error)
	BotAPIDeleteForumTopic(ctx context.Context, botID, chatID int64, topicID int) error
}

func apiForumTopic(topic domain.ChannelForumTopic) map[string]any {
	out := map[string]any{
		"message_thread_id": topic.TopicID,
		"name":              topic.Title,
		"icon_color":        topic.IconColor,
	}
	if topic.IconEmojiID != 0 {
		out["icon_custom_emoji_id"] = strconv.FormatInt(topic.IconEmojiID, 10)
	}
	return out
}

func (h *handler) forumTopicGateway(w http.ResponseWriter) (ForumTopicGatewayService, bool) {
	gateway, ok := h.gateway.(ForumTopicGatewayService)
	if !ok {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return nil, false
	}
	return gateway, true
}

func (h *handler) getForumTopicIconStickers(w http.ResponseWriter, r *http.Request, botID int64) {
	if _, ok := h.forumTopicGateway(w); !ok {
		return
	}
	// telesrv ships no dedicated topic-icon custom-emoji set, so the catalog is
	// empty; clients render the default colored icons.
	writeAPIOK(w, []map[string]any{})
}

func (h *handler) createForumTopic(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.forumTopicGateway(w)
	if !ok {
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
	name := strings.TrimSpace(values["name"])
	if name == "" || utf8.RuneCountInString(values["name"]) > domain.MaxChannelForumTopicTitleLength {
		writeAPIError(w, http.StatusBadRequest, "CHAT_TITLE_INVALID")
		return
	}
	iconEmojiID, err := apiInt64(values["icon_custom_emoji_id"])
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "VALUE_INVALID")
		return
	}
	iconColor := 0
	if raw, present := values["icon_color"]; present {
		parsed, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || parsed < 0 || parsed > 0xFFFFFF {
			writeAPIError(w, http.StatusBadRequest, "VALUE_INVALID")
			return
		}
		iconColor = parsed
	}
	topic, err := gateway.BotAPICreateForumTopic(r.Context(), botID, chatID, values["name"], iconColor, iconEmojiID)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, apiForumTopic(topic))
}

func (h *handler) editForumTopic(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.forumTopicGateway(w)
	if !ok {
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	chatID, topicID, ok := botAPIChatAndThreadID(values, w)
	if !ok {
		return
	}
	var title *string
	if raw, present := values["name"]; present {
		if strings.TrimSpace(raw) == "" || utf8.RuneCountInString(raw) > domain.MaxChannelForumTopicTitleLength {
			writeAPIError(w, http.StatusBadRequest, "CHAT_TITLE_INVALID")
			return
		}
		title = &raw
	}
	var iconEmojiID *int64
	if raw, present := values["icon_custom_emoji_id"]; present {
		parsed, err := apiInt64(raw)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "VALUE_INVALID")
			return
		}
		iconEmojiID = &parsed
	}
	topic, err := gateway.BotAPIEditForumTopic(r.Context(), botID, chatID, topicID, title, iconEmojiID)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, apiForumTopic(topic))
}

func (h *handler) closeForumTopic(w http.ResponseWriter, r *http.Request, botID int64) {
	h.setTopicStateByThreadID(w, r, botID, true, nil)
}

func (h *handler) reopenForumTopic(w http.ResponseWriter, r *http.Request, botID int64) {
	h.setTopicStateByThreadID(w, r, botID, false, nil)
}

func (h *handler) setTopicStateByThreadID(w http.ResponseWriter, r *http.Request, botID int64, closed bool, hidden *bool) {
	gateway, ok := h.forumTopicGateway(w)
	if !ok {
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	chatID, topicID, ok := botAPIChatAndThreadID(values, w)
	if !ok {
		return
	}
	c := closed
	if _, err := gateway.BotAPISetForumTopicState(r.Context(), botID, chatID, topicID, &c, hidden); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}

func (h *handler) editGeneralForumTopic(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.forumTopicGateway(w)
	if !ok {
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
	name := strings.TrimSpace(values["name"])
	if name == "" || utf8.RuneCountInString(values["name"]) > domain.MaxChannelForumTopicTitleLength {
		writeAPIError(w, http.StatusBadRequest, "CHAT_TITLE_INVALID")
		return
	}
	title := values["name"]
	topic, err := gateway.BotAPIEditForumTopic(r.Context(), botID, chatID, domain.ForumGeneralTopicID, &title, nil)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, apiForumTopic(topic))
}

func (h *handler) closeGeneralForumTopic(w http.ResponseWriter, r *http.Request, botID int64) {
	h.generalTopicState(w, r, botID, boolPtrValue(true), nil)
}

func (h *handler) reopenGeneralForumTopic(w http.ResponseWriter, r *http.Request, botID int64) {
	h.generalTopicState(w, r, botID, boolPtrValue(false), nil)
}

func (h *handler) hideGeneralForumTopic(w http.ResponseWriter, r *http.Request, botID int64) {
	h.generalTopicState(w, r, botID, nil, boolPtrValue(true))
}

func (h *handler) unhideGeneralForumTopic(w http.ResponseWriter, r *http.Request, botID int64) {
	h.generalTopicState(w, r, botID, nil, boolPtrValue(false))
}

func (h *handler) generalTopicState(w http.ResponseWriter, r *http.Request, botID int64, closed, hidden *bool) {
	gateway, ok := h.forumTopicGateway(w)
	if !ok {
		return
	}
	chatID, ok := botAPIChatID(r, w)
	if !ok {
		return
	}
	if _, err := gateway.BotAPISetForumTopicState(r.Context(), botID, chatID, domain.ForumGeneralTopicID, closed, hidden); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}

func (h *handler) deleteForumTopic(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.forumTopicGateway(w)
	if !ok {
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	chatID, topicID, ok := botAPIChatAndThreadID(values, w)
	if !ok {
		return
	}
	if err := gateway.BotAPIDeleteForumTopic(r.Context(), botID, chatID, topicID); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}

func botAPIChatAndThreadID(values map[string]string, w http.ResponseWriter) (int64, int, bool) {
	chatID, err := strconv.ParseInt(strings.TrimSpace(values["chat_id"]), 10, 64)
	if err != nil || chatID == 0 {
		writeAPIError(w, http.StatusBadRequest, "CHAT_ID_INVALID")
		return 0, 0, false
	}
	topicID, err := strconv.Atoi(strings.TrimSpace(values["message_thread_id"]))
	if err != nil || topicID <= 0 || topicID > domain.MaxMessageBoxID {
		writeAPIError(w, http.StatusBadRequest, "MESSAGE_THREAD_ID_INVALID")
		return 0, 0, false
	}
	return chatID, topicID, true
}

func boolPtrValue(v bool) *bool { return &v }
