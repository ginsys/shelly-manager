package api

import (
	"net/http"

	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/sync"
)

// GetPasswordsToEnter handles GET /api/v1/passwords-to-enter: the places whose password is gone, and
// whether passwords are stored readable. It holds names of records and of places, and no value.
func (h *Handler) GetPasswordsToEnter(w http.ResponseWriter, r *http.Request) {
	places, err := sync.LostPlaces(r.Context(), h.DB.GetDB())
	if err != nil {
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}
	readable, err := database.StoredReadable(h.DB.GetDB().WithContext(r.Context()))
	if err != nil {
		h.responseWriter().WriteInternalError(w, r, err)
		return
	}
	h.responseWriter().WriteSuccess(w, r, map[string]any{"places": places, "stored_readable": readable})
}
