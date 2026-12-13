package api

import (
	"errors"
	"net/http"

	"github.com/tricknotes/koroku/internal/store"
)

// handleSetPin pins or unpins an app for the requesting user. It only
// orders that user's app list, so it is neither an app setting nor an
// entry in the activity record (ARCHITECTURE 9.1).
func (s *Server) handleSetPin(pinned bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		app, ok := s.loadApp(w, r)
		if !ok {
			return
		}
		// Review apps have no row of their own in the list (ARCHITECTURE 9.9).
		if _, err := s.store.GetReviewApp(r.Context(), app.ID); err == nil {
			writeValidationError(w, fieldErrors{"slug": "is a review app, which has no row in the app list"})
			return
		} else if !errors.Is(err, store.ErrNotFound) {
			s.internalError(w, r, err)
			return
		}
		a, _ := actorFrom(r)
		if err := s.store.SetAppPin(r.Context(), a.UserID, app.ID, pinned, s.clock.Now()); err != nil {
			s.internalError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"pinned": pinned})
	}
}
