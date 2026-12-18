package botapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"telesrv/internal/domain"
)

// MessageForwardGatewayService exposes forward/copy of existing messages to the
// HTTP Bot API. It is optional; the production Router implements it over the
// same forward path as messages.forwardMessages.
type MessageForwardGatewayService interface {
	BotAPIForwardMessages(ctx context.Context, botID, toChatID, fromChatID int64, messageIDs []int, silent, protectContent bool, replyTo, topMsgID int) ([]domain.Message, error)
	BotAPICopyMessages(ctx context.Context, botID, toChatID, fromChatID int64, messageIDs []int, caption string, hasCaption bool, entities []domain.MessageEntity, silent, protectContent bool, replyTo, topMsgID int, markup *domain.MessageReplyMarkup) ([]domain.Message, error)
}

func (h *handler) forwardGateway(w http.ResponseWriter) (MessageForwardGatewayService, bool) {
	gateway, ok := h.gateway.(MessageForwardGatewayService)
	if !ok {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return nil, false
	}
	return gateway, true
}

func parseSingleForwardMessageID(values map[string]string) (int, bool) {
	if _, present := values["message_ids"]; present {
		return 0, false
	}
	id, err := strconv.Atoi(strings.TrimSpace(values["message_id"]))
	if err != nil || id <= 0 || id > domain.MaxMessageBoxID {
		return 0, false
	}
	return id, true
}

func parseBatchForwardMessageIDs(values map[string]string) ([]int, bool) {
	if _, present := values["message_id"]; present {
		return nil, false
	}
	var ids []int
	if err := json.Unmarshal([]byte(values["message_ids"]), &ids); err != nil || len(ids) == 0 || len(ids) > domain.MaxForwardMessageIDs {
		return nil, false
	}
	for _, id := range ids {
		if id <= 0 || id > domain.MaxMessageBoxID {
			return nil, false
		}
	}
	return ids, true
}

func (h *handler) forwardMessageTargets(values map[string]string, w http.ResponseWriter, batch bool) (toChatID, fromChatID int64, ids []int, replyTo, topMsgID int, ok bool) {
	toChatID, err := strconv.ParseInt(strings.TrimSpace(values["chat_id"]), 10, 64)
	if err != nil || toChatID == 0 {
		writeAPIError(w, http.StatusBadRequest, "CHAT_ID_INVALID")
		return
	}
	fromChatID, err = strconv.ParseInt(strings.TrimSpace(values["from_chat_id"]), 10, 64)
	if err != nil || fromChatID == 0 {
		writeAPIError(w, http.StatusBadRequest, "CHAT_ID_INVALID")
		return
	}
	if batch {
		ids, ok = parseBatchForwardMessageIDs(values)
	} else {
		var id int
		id, ok = parseSingleForwardMessageID(values)
		ids = []int{id}
	}
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "MESSAGE_ID_INVALID")
		return
	}
	replyTo = apiInt(values["reply_to_message_id"], 0)
	topMsgID = apiInt(values["message_thread_id"], 0)
	ok = true
	return
}

func (h *handler) forwardMessage(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.forwardGateway(w)
	if !ok {
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	toChatID, fromChatID, ids, replyTo, topMsgID, ok := h.forwardMessageTargets(values, w, false)
	if !ok {
		return
	}
	messages, err := gateway.BotAPIForwardMessages(r.Context(), botID, toChatID, fromChatID, ids, apiBool(values["disable_notification"]), apiBool(values["protect_content"]), replyTo, topMsgID)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	h.writeMessageResult(w, r, botID, messages)
}

func (h *handler) forwardMessages(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.forwardGateway(w)
	if !ok {
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	toChatID, fromChatID, ids, replyTo, topMsgID, ok := h.forwardMessageTargets(values, w, true)
	if !ok {
		return
	}
	messages, err := gateway.BotAPIForwardMessages(r.Context(), botID, toChatID, fromChatID, ids, apiBool(values["disable_notification"]), apiBool(values["protect_content"]), replyTo, topMsgID)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	h.writeMessageIDsResult(w, messages)
}

func (h *handler) copyMessage(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.forwardGateway(w)
	if !ok {
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	toChatID, fromChatID, ids, replyTo, topMsgID, ok := h.forwardMessageTargets(values, w, false)
	if !ok {
		return
	}
	caption, entities, hasCaption, ok := h.copyCaption(values, w)
	if !ok {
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
	messages, err := gateway.BotAPICopyMessages(r.Context(), botID, toChatID, fromChatID, ids, caption, hasCaption, entities, apiBool(values["disable_notification"]), apiBool(values["protect_content"]), replyTo, topMsgID, markup)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	h.writeMessageResult(w, r, botID, messages)
}

func (h *handler) copyMessages(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.forwardGateway(w)
	if !ok {
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	toChatID, fromChatID, ids, replyTo, topMsgID, ok := h.forwardMessageTargets(values, w, true)
	if !ok {
		return
	}
	messages, err := gateway.BotAPICopyMessages(r.Context(), botID, toChatID, fromChatID, ids, "", false, nil, apiBool(values["disable_notification"]), apiBool(values["protect_content"]), replyTo, topMsgID, nil)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	h.writeMessageIDsResult(w, messages)
}

func (h *handler) copyCaption(values map[string]string, w http.ResponseWriter) (caption string, entities []domain.MessageEntity, hasCaption, ok bool) {
	raw, present := values["caption"]
	if !present {
		return "", nil, false, true
	}
	text, ents, err := botAPIFormattedTextRaw(raw, values["parse_mode"], values["caption_entities"], domain.MaxEphemeralCaptionLength, false)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return "", nil, false, false
	}
	return text, ents, true, true
}

func (h *handler) messageUsers(r *http.Request, botID int64) []domain.User {
	users := []domain.User(nil)
	if self, err := h.gateway.BotAPISelf(r.Context(), botID); err == nil && self.ID != 0 {
		users = append(users, self)
	}
	return users
}

func (h *handler) writeMessageResult(w http.ResponseWriter, r *http.Request, botID int64, messages []domain.Message) {
	if len(messages) == 0 {
		writeAPIError(w, http.StatusBadRequest, "MESSAGE_ID_INVALID")
		return
	}
	writeAPIOK(w, apiMessage(botID, messages[0], h.messageUsers(r, botID)))
}

func (h *handler) writeMessageIDsResult(w http.ResponseWriter, messages []domain.Message) {
	out := make([]map[string]any, 0, len(messages))
	for _, msg := range messages {
		out = append(out, map[string]any{"message_id": msg.ID})
	}
	writeAPIOK(w, out)
}
