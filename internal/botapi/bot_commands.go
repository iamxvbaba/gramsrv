package botapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"telesrv/internal/domain"
)

const maxBotAPICommands = 100

var errBotCommandScopeUnsupported = errors.New("BOT_COMMAND_SCOPE_UNSUPPORTED")

func botAPIPeerFromScopeChatID(chatID int64) (domain.Peer, bool) {
	if chatID > 0 {
		return domain.Peer{Type: domain.PeerTypeUser, ID: chatID}, true
	}
	// Supergroups/channels are addressed as -1000000000000 - channel_id.
	channelID := -chatID - botAPIChannelChatIDBase
	if channelID > 0 {
		return domain.Peer{Type: domain.PeerTypeChannel, ID: channelID}, true
	}
	return domain.Peer{}, false
}

func botCommandScopeFromAPI(values map[string]string) (domain.BotCommandScope, error) {
	out := domain.BotCommandScope{LangCode: strings.TrimSpace(values["language_code"])}
	if len(out.LangCode) > domain.MaxBotLanguageCodeLen {
		return domain.BotCommandScope{}, errBotCommandScopeUnsupported
	}
	raw := strings.TrimSpace(values["scope"])
	if raw == "" {
		out.Kind = domain.BotCommandScopeKindDefault
		normalized, ok := domain.NormalizeBotCommandScope(out)
		if !ok {
			return domain.BotCommandScope{}, errBotCommandScopeUnsupported
		}
		return normalized, nil
	}
	var scope struct {
		Type   string `json:"type"`
		ChatID int64  `json:"chat_id"`
		UserID int64  `json:"user_id"`
	}
	if json.Unmarshal([]byte(raw), &scope) != nil {
		return domain.BotCommandScope{}, errBotCommandScopeUnsupported
	}
	switch scope.Type {
	case "default":
		out.Kind = domain.BotCommandScopeKindDefault
	case "all_private_chats":
		out.Kind = domain.BotCommandScopeKindUsers
	case "all_group_chats":
		out.Kind = domain.BotCommandScopeKindChats
	case "all_chat_administrators":
		out.Kind = domain.BotCommandScopeKindChatAdmins
	case "chat", "chat_administrator":
		peer, ok := botAPIPeerFromScopeChatID(scope.ChatID)
		if !ok {
			return domain.BotCommandScope{}, errBotCommandScopeUnsupported
		}
		if scope.Type == "chat" {
			out.Kind = domain.BotCommandScopeKindPeer
		} else {
			out.Kind = domain.BotCommandScopeKindPeerAdmins
		}
		out.Peer = peer
	case "chat_member":
		peer, ok := botAPIPeerFromScopeChatID(scope.ChatID)
		if !ok || scope.UserID <= 0 {
			return domain.BotCommandScope{}, errBotCommandScopeUnsupported
		}
		out.Kind = domain.BotCommandScopeKindPeerUser
		out.Peer = peer
		out.UserID = scope.UserID
	default:
		return domain.BotCommandScope{}, errBotCommandScopeUnsupported
	}
	normalized, ok := domain.NormalizeBotCommandScope(out)
	if !ok {
		return domain.BotCommandScope{}, errBotCommandScopeUnsupported
	}
	return normalized, nil
}

func (h *handler) setMyCommands(w http.ResponseWriter, r *http.Request, botID int64) {
	values, err := requestValues(r)
	if err != nil || h.bots == nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	scope, err := botCommandScopeFromAPI(values)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	var input []struct {
		Command     string `json:"command"`
		Description string `json:"description"`
		IsEphemeral bool   `json:"is_ephemeral"`
	}
	if json.Unmarshal([]byte(values["commands"]), &input) != nil || len(input) > maxBotAPICommands {
		writeAPIError(w, http.StatusBadRequest, "BOT_COMMAND_INVALID")
		return
	}
	commands := make([]domain.BotCommand, 0, len(input))
	for _, command := range input {
		commands = append(commands, domain.BotCommand{
			Command: command.Command, Description: command.Description, Ephemeral: command.IsEphemeral,
		})
	}
	if _, err := h.bots.SetBotCommandsForScope(r.Context(), botID, scope, commands); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}

func (h *handler) deleteMyCommands(w http.ResponseWriter, r *http.Request, botID int64) {
	values, err := requestValues(r)
	if err != nil || h.bots == nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	scope, err := botCommandScopeFromAPI(values)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := h.bots.SetBotCommandsForScope(r.Context(), botID, scope, nil); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}

func (h *handler) getMyCommands(w http.ResponseWriter, r *http.Request, botID int64) {
	values, err := requestValues(r)
	if err != nil || h.bots == nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	scope, err := botCommandScopeFromAPI(values)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	commands, err := h.bots.GetBotCommandsForScope(r.Context(), botID, scope)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	out := make([]map[string]any, 0, len(commands))
	for _, command := range commands {
		item := map[string]any{"command": command.Command, "description": command.Description}
		if command.Ephemeral {
			item["is_ephemeral"] = true
		}
		out = append(out, item)
	}
	writeAPIOK(w, out)
}

func botAPICommandMenuChatID(values map[string]string) (int64, bool, error) {
	raw := strings.TrimSpace(values["chat_id"])
	if raw == "" {
		return 0, false, nil
	}
	chatID, err := strconv.ParseInt(raw, 10, 64)
	// bots.setBotMenuButton only supports a per-user target and TL user ids are
	// 32-bit signed positive values; larger/negative values cannot identify a user.
	if err != nil || chatID <= 0 || chatID > 1<<31-1 {
		return 0, false, errors.New("CHAT_ID_INVALID")
	}
	return chatID, true, nil
}
