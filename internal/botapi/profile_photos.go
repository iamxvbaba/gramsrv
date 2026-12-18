package botapi

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"telesrv/internal/domain"
)

// ProfilePhotoGatewayService exposes a user's profile photo album to the HTTP
// Bot API. It is optional so lightweight gateways keep the smaller core
// interface; the production Router implements it over the same Files profile
// album as photos.getUserPhotos.
type ProfilePhotoGatewayService interface {
	BotAPIGetUserProfilePhotos(ctx context.Context, botID, userID int64, offset, limit int) ([]domain.Photo, int, error)
}

func (h *handler) getUserProfilePhotos(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.gateway.(ProfilePhotoGatewayService)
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
	offset := apiInt(values["offset"], 0)
	if offset < 0 {
		writeAPIError(w, http.StatusBadRequest, "OFFSET_INVALID")
		return
	}
	limit := 100
	if raw := strings.TrimSpace(values["limit"]); raw != "" {
		limit = apiInt(raw, 0)
		if limit < 1 || limit > 100 {
			writeAPIError(w, http.StatusBadRequest, "LIMIT_INVALID")
			return
		}
	}
	photos, total, err := gateway.BotAPIGetUserProfilePhotos(r.Context(), botID, userID, offset, limit)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	groups := make([][]map[string]any, 0, len(photos))
	for _, photo := range photos {
		sizes := apiPhotoSizes(botID, photo)
		if sizes == nil {
			sizes = []map[string]any{}
		}
		groups = append(groups, sizes)
	}
	writeAPIOK(w, map[string]any{
		"total_count": total,
		"photos":      groups,
	})
}
