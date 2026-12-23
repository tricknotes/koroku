package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/tricknotes/koroku/internal/store"
)

// errorPageJSON is the response shape of the error page of an app.
type errorPageJSON struct {
	// Available says whether this host can show pages of apps.
	Available  bool       `json:"available"`
	Configured bool       `json:"configured"`
	HTML       string     `json:"html"`
	UpdatedAt  *time.Time `json:"updated_at"`
}

type errorPageInput struct {
	HTML string `json:"html"`
}

// errorPagesAvailable reports whether Caddy can serve the pages of the apps:
// it runs, and koroku has a directory to hand them over in.
func (s *Server) errorPagesAvailable() bool {
	return s.cfg.Caddy.Enabled && s.cfg.Caddy.ErrorPagesDir != ""
}

func (s *Server) handleGetErrorPage(w http.ResponseWriter, r *http.Request) {
	app, ok := s.loadApp(w, r)
	if !ok {
		return
	}
	s.answerErrorPage(w, r, app)
}

func (s *Server) answerErrorPage(w http.ResponseWriter, r *http.Request, app store.App) {
	out := errorPageJSON{Available: s.errorPagesAvailable()}
	page, err := s.store.GetErrorPage(r.Context(), app.ID)
	switch {
	case err == nil:
		out.Configured, out.HTML, out.UpdatedAt = true, page.HTML, &page.UpdatedAt
	case !errors.Is(err, store.ErrNotFound):
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// handlePutErrorPage sets the page visitors see while the app is stopped or
// does not respond (ARCHITECTURE 8.5). It applies at once.
func (s *Server) handlePutErrorPage(w http.ResponseWriter, r *http.Request) {
	app, ok := s.loadApp(w, r)
	if !ok {
		return
	}
	if !s.errorPagesAvailable() {
		writeError(w, http.StatusServiceUnavailable, "not_configured", "this host has no reverse proxy or no directory for error pages ([caddy] error_pages_dir)")
		return
	}
	var in errorPageInput
	if !decodeJSON(w, r, &in) {
		return
	}
	html := strings.ReplaceAll(in.HTML, "\r\n", "\n")
	switch {
	case strings.TrimSpace(html) == "":
		writeValidationError(w, fieldErrors{"html": "is required; delete the page to go back to the default"})
		return
	case len(html) > store.MaxErrorPageBytes:
		writeValidationError(w, fieldErrors{"html": fmt.Sprintf("must be at most %d KiB", store.MaxErrorPageBytes>>10)})
		return
	case strings.ContainsRune(html, 0):
		writeValidationError(w, fieldErrors{"html": "must be text"})
		return
	}
	before, err := s.store.GetErrorPage(r.Context(), app.ID)
	created := errors.Is(err, store.ErrNotFound)
	if err != nil && !created {
		s.internalError(w, r, err)
		return
	}
	if created || before.HTML != html {
		if err := s.store.PutErrorPage(r.Context(), store.ErrorPage{AppID: app.ID, HTML: html, UpdatedAt: s.clock.Now()}); err != nil {
			s.internalError(w, r, err)
			return
		}
		s.recordActivity(r, app.ID, actErrorPageSet, map[string]any{"created": created, "bytes": len(html)})
	}
	if !s.publishErrorPages(w, r, app) {
		return
	}
	s.answerErrorPage(w, r, app)
}

// handleDeleteErrorPage goes back to koroku's own page.
func (s *Server) handleDeleteErrorPage(w http.ResponseWriter, r *http.Request) {
	app, ok := s.loadApp(w, r)
	if !ok {
		return
	}
	err := s.store.DeleteErrorPage(r.Context(), app.ID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "error_page_not_found", "the app has no error page of its own")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.recordActivity(r, app.ID, actErrorPageRemoved, nil)
	if !s.publishErrorPages(w, r, app) {
		return
	}
	s.answerErrorPage(w, r, app)
}

// publishErrorPages hands the saved pages to Caddy. A failure is answered:
// the database holds the change and the next sync tries again, but until
// then visitors get what was there before.
func (s *Server) publishErrorPages(w http.ResponseWriter, r *http.Request, app store.App) bool {
	if s.router == nil {
		return true
	}
	if err := s.router.SyncErrorPages(r.Context()); err != nil {
		s.log.Error("writing the error pages failed", "app", app.Slug, "error", err)
		writeError(w, http.StatusInternalServerError, "error_page_not_published",
			"the change is saved, but the file for the reverse proxy could not be written; koroku tries again within 5 minutes")
		return false
	}
	return true
}
