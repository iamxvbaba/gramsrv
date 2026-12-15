package botapi

import (
	"encoding/json"
	"net/http"
	"strings"

	"telesrv/internal/domain"
)

func (h *handler) getMyDefaultAdministratorRights(w http.ResponseWriter, r *http.Request, botID int64) {
	if h.bots == nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	rights, _, err := h.bots.GetBotDefaultAdminRights(r.Context(), botID, apiBool(values["for_channels"]))
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
		return
	}
	writeAPIOK(w, apiChatAdministratorRightsMap(rights))
}

func (h *handler) setMyDefaultAdministratorRights(w http.ResponseWriter, r *http.Request, botID int64) {
	if h.bots == nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	var rights domain.ChannelAdminRights
	if raw := strings.TrimSpace(values["rights"]); raw != "" {
		var parsed apiChatAdministratorRights
		if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
			writeAPIError(w, http.StatusBadRequest, "RIGHTS_INVALID")
			return
		}
		rights = domainAdminRightsFromAPI(parsed)
	}
	if err := h.bots.SetBotDefaultAdminRights(r.Context(), botID, apiBool(values["for_channels"]), rights); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}

// closeBot answers the Bot API close method. The HTTP gateway owns no separate
// bot "instance" to shut down between environments, so this is an acknowledged
// no-op, exactly as the method is specified.
func (h *handler) closeBot(w http.ResponseWriter, r *http.Request, botID int64) {
	writeAPIOK(w, true)
}

// logOut answers the Bot API logOut method. telesrv is self-hosted, so there is
// no cloud session to migrate; the bot token remains valid until it is revoked
// with BotFather / the owner's token tools.
func (h *handler) logOutBot(w http.ResponseWriter, r *http.Request, botID int64) {
	writeAPIOK(w, true)
}
