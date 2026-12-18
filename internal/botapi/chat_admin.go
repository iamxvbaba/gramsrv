package botapi

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"telesrv/internal/domain"
)

// ChatAdminGatewayService exposes chat info, membership administration and
// chat settings to the HTTP Bot API. It is optional so lightweight gateways
// keep the smaller core interface; the production Router implements it over the
// same channel/message state machines as the MTProto channels.* methods.
type ChatAdminGatewayService interface {
	BotAPIGetChatChannel(ctx context.Context, botID, chatID int64) (domain.ChannelView, error)
	BotAPIGetChatUser(ctx context.Context, botID, userID int64) (domain.User, error)
	BotAPIGetChatMember(ctx context.Context, botID, chatID, userID int64) (domain.Channel, domain.ChannelMember, domain.ChannelMember, domain.User, error)
	BotAPIGetChatAdministrators(ctx context.Context, botID, chatID int64) (domain.Channel, domain.ChannelMember, []domain.ChannelMember, []domain.User, error)
	BotAPIGetChatMemberCount(ctx context.Context, botID, chatID int64) (int, error)
	BotAPIGetUserChatBoosts(ctx context.Context, botID, chatID, userID int64) (domain.PremiumBoostList, error)
	BotAPILeaveChat(ctx context.Context, botID, chatID int64) error
	BotAPISetChatTitle(ctx context.Context, botID, chatID int64, title string) error
	BotAPISetChatDescription(ctx context.Context, botID, chatID int64, description string) error
	BotAPISetChatPhoto(ctx context.Context, botID, chatID int64, file domain.BotAPIFileInput) error
	BotAPIDeleteChatPhoto(ctx context.Context, botID, chatID int64) error
	BotAPIPinChatMessage(ctx context.Context, botID, chatID int64, messageID int, silent bool) error
	BotAPIUnpinChatMessage(ctx context.Context, botID, chatID int64, messageID int) error
	BotAPIUnpinAllChatMessages(ctx context.Context, botID, chatID int64) error
	BotAPIBanChatMember(ctx context.Context, botID, chatID, userID int64, untilDate int64, revoke bool) error
	BotAPIUnbanChatMember(ctx context.Context, botID, chatID, userID int64, onlyIfBanned bool) error
	BotAPIRestrictChatMember(ctx context.Context, botID, chatID, userID int64, permissions domain.ChannelBannedRights, untilDate int) error
	BotAPIPromoteChatMember(ctx context.Context, botID, chatID, userID int64, rights domain.ChannelAdminRights) error
	BotAPISetChatPermissions(ctx context.Context, botID, chatID int64, permissions domain.ChannelBannedRights) error
}

const (
	maxBotAPIChatTitleRunes       = 128
	maxBotAPIChatDescriptionRunes = 255
)

func (h *handler) chatAdminGateway(w http.ResponseWriter) (ChatAdminGatewayService, bool) {
	gateway, ok := h.gateway.(ChatAdminGatewayService)
	if !ok {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return nil, false
	}
	return gateway, true
}

func (h *handler) getChat(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.chatAdminGateway(w)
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
	if chatID > 0 {
		user, err := gateway.BotAPIGetChatUser(r.Context(), botID, chatID)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
			return
		}
		writeAPIOK(w, apiPrivateChat(user))
		return
	}
	view, err := gateway.BotAPIGetChatChannel(r.Context(), botID, chatID)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, apiChannelChat(view.Channel))
}

func (h *handler) getChatMemberCount(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.chatAdminGateway(w)
	if !ok {
		return
	}
	chatID, ok := botAPIChatID(r, w)
	if !ok {
		return
	}
	count, err := gateway.BotAPIGetChatMemberCount(r.Context(), botID, chatID)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, count)
}

func (h *handler) getChatAdministrators(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.chatAdminGateway(w)
	if !ok {
		return
	}
	chatID, ok := botAPIChatID(r, w)
	if !ok {
		return
	}
	_, viewer, members, users, err := gateway.BotAPIGetChatAdministrators(r.Context(), botID, chatID)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	byID := make(map[int64]domain.User, len(users))
	for _, u := range users {
		byID[u.ID] = u
	}
	out := make([]map[string]any, 0, len(members))
	for _, member := range members {
		out = append(out, apiChatMember(member, byID, canEditAdmin(viewer, member)))
	}
	writeAPIOK(w, out)
}

func (h *handler) getChatMember(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.chatAdminGateway(w)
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
	userID, err := strconv.ParseInt(strings.TrimSpace(values["user_id"]), 10, 64)
	if err != nil || userID <= 0 {
		writeAPIError(w, http.StatusBadRequest, "USER_ID_INVALID")
		return
	}
	if chatID > 0 {
		// A private chat has exactly two participants: the bot and the peer. A
		// user outside that pair is not a participant.
		if userID != chatID && userID != botID {
			writeAPIError(w, http.StatusBadRequest, "USER_NOT_PARTICIPANT")
			return
		}
		writeAPIOK(w, apiChatMember(domain.ChannelMember{UserID: userID, Role: domain.ChannelRoleMember, Status: domain.ChannelMemberActive}, nil, false))
		return
	}
	_, member, viewer, user, err := gateway.BotAPIGetChatMember(r.Context(), botID, chatID, userID)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	byID := map[int64]domain.User{}
	if user.ID != 0 {
		byID[user.ID] = user
	}
	writeAPIOK(w, apiChatMember(member, byID, canEditAdmin(viewer, member)))
}

func (h *handler) getUserChatBoosts(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.chatAdminGateway(w)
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
	userID, err := strconv.ParseInt(strings.TrimSpace(values["user_id"]), 10, 64)
	if err != nil || userID <= 0 {
		writeAPIError(w, http.StatusBadRequest, "USER_ID_INVALID")
		return
	}
	list, err := gateway.BotAPIGetUserChatBoosts(r.Context(), botID, chatID, userID)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	byID := make(map[int64]domain.User, len(list.Users))
	for _, u := range list.Users {
		byID[u.ID] = u
	}
	boosts := make([]map[string]any, 0, len(list.Boosts))
	for _, slot := range list.Boosts {
		boost := map[string]any{
			"boost_id":        slot.Slot,
			"add_date":        slot.Date,
			"expiration_date": slot.Expires,
			"source": map[string]any{
				"type": "premium",
				"user": apiUser(byID[slot.UserID]),
			},
		}
		boosts = append(boosts, boost)
	}
	writeAPIOK(w, map[string]any{"boosts": boosts})
}

func (h *handler) leaveChat(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.chatAdminGateway(w)
	if !ok {
		return
	}
	chatID, ok := botAPIChatID(r, w)
	if !ok {
		return
	}
	if err := gateway.BotAPILeaveChat(r.Context(), botID, chatID); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}

func (h *handler) setChatTitle(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.chatAdminGateway(w)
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
	title := strings.TrimSpace(values["title"])
	if title == "" || utf8.RuneCountInString(values["title"]) > maxBotAPIChatTitleRunes {
		writeAPIError(w, http.StatusBadRequest, "CHAT_TITLE_INVALID")
		return
	}
	if err := gateway.BotAPISetChatTitle(r.Context(), botID, chatID, values["title"]); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}

func (h *handler) setChatDescription(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.chatAdminGateway(w)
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
	if utf8.RuneCountInString(values["description"]) > maxBotAPIChatDescriptionRunes {
		writeAPIError(w, http.StatusBadRequest, "CHAT_DESCRIPTION_INVALID")
		return
	}
	if err := gateway.BotAPISetChatDescription(r.Context(), botID, chatID, values["description"]); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}

func (h *handler) setChatPhoto(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.chatAdminGateway(w)
	if !ok {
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
	file, ok := botAPIFileInput(botID, values["photo"], files, "photo", values)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "FILE_ID_INVALID")
		return
	}
	if err := gateway.BotAPISetChatPhoto(r.Context(), botID, chatID, file); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}

func (h *handler) deleteChatPhoto(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.chatAdminGateway(w)
	if !ok {
		return
	}
	chatID, ok := botAPIChatID(r, w)
	if !ok {
		return
	}
	if err := gateway.BotAPIDeleteChatPhoto(r.Context(), botID, chatID); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}

func (h *handler) pinChatMessage(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.chatAdminGateway(w)
	if !ok {
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	chatID, messageID, ok := botAPIChatAndMessageID(values, w)
	if !ok {
		return
	}
	if err := gateway.BotAPIPinChatMessage(r.Context(), botID, chatID, messageID, apiBool(values["disable_notification"])); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}

func (h *handler) unpinChatMessage(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.chatAdminGateway(w)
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
	messageID, err := strconv.Atoi(strings.TrimSpace(values["message_id"]))
	if err != nil || messageID <= 0 {
		writeAPIError(w, http.StatusBadRequest, "MESSAGE_ID_INVALID")
		return
	}
	if err := gateway.BotAPIUnpinChatMessage(r.Context(), botID, chatID, messageID); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}

func (h *handler) unpinAllChatMessages(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.chatAdminGateway(w)
	if !ok {
		return
	}
	chatID, ok := botAPIChatID(r, w)
	if !ok {
		return
	}
	if err := gateway.BotAPIUnpinAllChatMessages(r.Context(), botID, chatID); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}

func (h *handler) banChatMember(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.chatAdminGateway(w)
	if !ok {
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	chatID, userID, ok := botAPIChatAndUserID(values, w)
	if !ok {
		return
	}
	untilDate := int64(apiInt64Fallback(values["until_date"]))
	if err := gateway.BotAPIBanChatMember(r.Context(), botID, chatID, userID, untilDate, apiBool(values["revoke_messages"])); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}

func (h *handler) unbanChatMember(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.chatAdminGateway(w)
	if !ok {
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	chatID, userID, ok := botAPIChatAndUserID(values, w)
	if !ok {
		return
	}
	if err := gateway.BotAPIUnbanChatMember(r.Context(), botID, chatID, userID, apiBool(values["only_if_banned"])); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}

func (h *handler) restrictChatMember(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.chatAdminGateway(w)
	if !ok {
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	chatID, userID, ok := botAPIChatAndUserID(values, w)
	if !ok {
		return
	}
	permissions, err := parseAPIChatPermissions(values["permissions"])
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	untilDate := apiInt64Fallback(values["until_date"])
	if untilDate > 0 && untilDate <= 2147483647 {
		permissions.UntilDate = int(untilDate)
	}
	if err := gateway.BotAPIRestrictChatMember(r.Context(), botID, chatID, userID, permissions, int(untilDate)); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}

func (h *handler) promoteChatMember(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.chatAdminGateway(w)
	if !ok {
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	chatID, userID, ok := botAPIChatAndUserID(values, w)
	if !ok {
		return
	}
	rights := domain.ChannelAdminRights{
		Anonymous:            apiBool(values["is_anonymous"]),
		ManageChat:           apiBool(values["can_manage_chat"]),
		DeleteMessages:       apiBool(values["can_delete_messages"]),
		ManageCall:           apiBool(values["can_manage_video_chats"]),
		BanUsers:             apiBool(values["can_restrict_members"]),
		AddAdmins:            apiBool(values["can_promote_members"]),
		ChangeInfo:           apiBool(values["can_change_info"]),
		InviteUsers:          apiBool(values["can_invite_users"]),
		PostStories:          apiBool(values["can_post_stories"]),
		EditStories:          apiBool(values["can_edit_stories"]),
		DeleteStories:        apiBool(values["can_delete_stories"]),
		PostMessages:         apiBool(values["can_post_messages"]),
		EditMessages:         apiBool(values["can_edit_messages"]),
		PinMessages:          apiBool(values["can_pin_messages"]),
		ManageTopics:         apiBool(values["can_manage_topics"]),
		ManageDirectMessages: apiBool(values["can_manage_direct_messages"]),
	}
	if err := gateway.BotAPIPromoteChatMember(r.Context(), botID, chatID, userID, rights); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}

func (h *handler) setChatPermissions(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.chatAdminGateway(w)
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
	permissions, err := parseAPIChatPermissions(values["permissions"])
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := gateway.BotAPISetChatPermissions(r.Context(), botID, chatID, permissions); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}

func botAPIChatID(r *http.Request, w http.ResponseWriter) (int64, bool) {
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return 0, false
	}
	chatID, err := strconv.ParseInt(strings.TrimSpace(values["chat_id"]), 10, 64)
	if err != nil || chatID == 0 {
		writeAPIError(w, http.StatusBadRequest, "CHAT_ID_INVALID")
		return 0, false
	}
	return chatID, true
}

func botAPIChatAndMessageID(values map[string]string, w http.ResponseWriter) (int64, int, bool) {
	chatID, err := strconv.ParseInt(strings.TrimSpace(values["chat_id"]), 10, 64)
	if err != nil || chatID == 0 {
		writeAPIError(w, http.StatusBadRequest, "CHAT_ID_INVALID")
		return 0, 0, false
	}
	messageID, err := strconv.Atoi(strings.TrimSpace(values["message_id"]))
	if err != nil || messageID <= 0 {
		writeAPIError(w, http.StatusBadRequest, "MESSAGE_ID_INVALID")
		return 0, 0, false
	}
	return chatID, messageID, true
}

func botAPIChatAndUserID(values map[string]string, w http.ResponseWriter) (int64, int64, bool) {
	chatID, err := strconv.ParseInt(strings.TrimSpace(values["chat_id"]), 10, 64)
	if err != nil || chatID == 0 {
		writeAPIError(w, http.StatusBadRequest, "CHAT_ID_INVALID")
		return 0, 0, false
	}
	userID, err := strconv.ParseInt(strings.TrimSpace(values["user_id"]), 10, 64)
	if err != nil || userID <= 0 {
		writeAPIError(w, http.StatusBadRequest, "USER_ID_INVALID")
		return 0, 0, false
	}
	return chatID, userID, true
}

func apiInt64Fallback(raw string) int64 {
	value, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0
	}
	return value
}
