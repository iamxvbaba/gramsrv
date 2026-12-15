package botapi

import (
	"errors"
	"net/http"
	"strings"

	"telesrv/internal/domain"
)

// validateBotProfileLanguage mirrors the commands scope rule: only the
// default (empty) language_code is supported, because the bot profile store
// keeps a single-language name and description.
func validateBotProfileLanguage(values map[string]string) error {
	if strings.TrimSpace(values["language_code"]) != "" {
		return errors.New("BOT_PROFILE_LANGUAGE_UNSUPPORTED")
	}
	return nil
}

func (h *handler) getMyName(w http.ResponseWriter, r *http.Request, botID int64) {
	values, err := requestValues(r)
	if err != nil || h.bots == nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	if err := validateBotProfileLanguage(values); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	name, _, _, err := h.bots.GetBotInfo(r.Context(), botID)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, map[string]any{"name": name})
}

func (h *handler) setMyName(w http.ResponseWriter, r *http.Request, botID int64) {
	values, err := requestValues(r)
	if err != nil || h.bots == nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	if err := validateBotProfileLanguage(values); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := h.bots.SetBotInfo(r.Context(), botID, domain.BotInfoUpdate{
		SetName: true,
		Name:    values["name"],
	}); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}

func (h *handler) getMyDescription(w http.ResponseWriter, r *http.Request, botID int64) {
	values, err := requestValues(r)
	if err != nil || h.bots == nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	if err := validateBotProfileLanguage(values); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	_, _, description, err := h.bots.GetBotInfo(r.Context(), botID)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, map[string]any{"description": description})
}

func (h *handler) setMyDescription(w http.ResponseWriter, r *http.Request, botID int64) {
	values, err := requestValues(r)
	if err != nil || h.bots == nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	if err := validateBotProfileLanguage(values); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	description, present := values["description"]
	if !present {
		writeAPIOK(w, true)
		return
	}
	if _, err := h.bots.SetBotInfo(r.Context(), botID, domain.BotInfoUpdate{
		SetDescription: true,
		Description:    description,
	}); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}

func (h *handler) getMyShortDescription(w http.ResponseWriter, r *http.Request, botID int64) {
	values, err := requestValues(r)
	if err != nil || h.bots == nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	if err := validateBotProfileLanguage(values); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	_, about, _, err := h.bots.GetBotInfo(r.Context(), botID)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, map[string]any{"short_description": about})
}

func (h *handler) setMyShortDescription(w http.ResponseWriter, r *http.Request, botID int64) {
	values, err := requestValues(r)
	if err != nil || h.bots == nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	if err := validateBotProfileLanguage(values); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	shortDescription, present := values["short_description"]
	if !present {
		writeAPIOK(w, true)
		return
	}
	if _, err := h.bots.SetBotInfo(r.Context(), botID, domain.BotInfoUpdate{
		SetAbout: true,
		About:    shortDescription,
	}); err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, true)
}
