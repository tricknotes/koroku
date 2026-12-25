package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tricknotes/koroku/internal/compose"
	"github.com/tricknotes/koroku/internal/deploy"
	"github.com/tricknotes/koroku/internal/store"
)

// LinkManager links apps to each other (ARCHITECTURE 6.4). *deploy.Engine
// implements it.
type LinkManager interface {
	CreateLink(ctx context.Context, app, target store.App, name string, services []string) (store.Link, error)
	DeleteLink(ctx context.Context, app store.App, id int64) (store.Link, error)
	LinkStates(ctx context.Context, links []store.Link) map[int64]string
}

// linkJSON is a link as one of its apps shows it.
type linkJSON struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// App is the app at the other end; null when the requesting member has
	// no role on it (ARCHITECTURE 10.7).
	App      *pairedAppJSON `json:"app"`
	Services []string       `json:"services"`
	// URL is what the calling app's services use; "" on the target.
	URL       string    `json:"url,omitempty"`
	State     string    `json:"state"`
	CreatedAt time.Time `json:"created_at"`
}

type linksJSON struct {
	// Calls are the links this app reaches others through, CalledBy the
	// ones others reach it through.
	Calls    []linkJSON `json:"calls"`
	CalledBy []linkJSON `json:"called_by"`
}

func (s *Server) handleListLinks(w http.ResponseWriter, r *http.Request) {
	app, ok := s.loadApp(w, r)
	if !ok {
		return
	}
	s.writeLinks(w, r, app, http.StatusOK)
}

func (s *Server) writeLinks(w http.ResponseWriter, r *http.Request, app store.App, status int) {
	links, err := s.store.ListLinksOf(r.Context(), app.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := linksJSON{Calls: []linkJSON{}, CalledBy: []linkJSON{}}
	var states map[int64]string
	if len(links) > 0 && s.links != nil {
		states = s.links.LinkStates(r.Context(), links)
	}
	for _, l := range links {
		j := linkJSON{ID: l.ID, Name: l.Name, Services: l.Services, State: states[l.ID], CreatedAt: l.CreatedAt}
		if j.State == "" {
			j.State = deploy.LinkUnknown
		}
		otherID := l.TargetID
		if l.TargetID == app.ID {
			otherID = l.AppID
		}
		other, err := s.store.GetAppByID(r.Context(), otherID)
		if errors.Is(err, store.ErrNotFound) {
			continue // deleted since the listing, and the link with it
		}
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		lvl, err := s.appLevel(r, other)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		if lvl >= levelView {
			j.App = &pairedAppJSON{Slug: other.Slug, Environment: other.Environment}
		} else if l.AppID != app.ID {
			j.Services = []string{} // the other app's
		}
		if l.AppID == app.ID {
			j.URL = fmt.Sprintf("http://%s:%d", l.Name, other.WebPort)
			out.Calls = append(out.Calls, j)
		} else {
			out.CalledBy = append(out.CalledBy, j)
		}
	}
	writeJSON(w, status, out)
}

// linkInput is the body of POST. Without services, the public service uses
// the link.
type linkInput struct {
	Name     string   `json:"name"`
	App      string   `json:"app"`
	Services []string `json:"services"`
}

func (s *Server) handleCreateLink(w http.ResponseWriter, r *http.Request) {
	app, ok := s.loadApp(w, r)
	if !ok || !s.requireRecentAuth(w, r) {
		return
	}
	var in linkInput
	if !decodeJSON(w, r, &in) {
		return
	}
	errs := fieldErrors{}
	name := strings.TrimSpace(in.Name)
	if !compose.ValidLinkName(name) {
		errs.add("name", "must be 1 to 63 lowercase letters, digits and hyphens, and start and end with a letter or a digit")
	}
	services := slices.Clone(in.Services)
	if len(services) == 0 {
		services = []string{app.WebService}
	}
	slices.Sort(services)
	services = slices.Compact(services)
	for _, service := range services {
		if !servicePattern.MatchString(service) {
			errs.add("services", "must be names of services of this app")
		}
	}
	target, err := s.store.GetApp(r.Context(), in.App)
	switch {
	case errors.Is(err, store.ErrNotFound):
		errs.add("app", "there is no app of this name")
	case err != nil:
		s.internalError(w, r, err)
		return
	case target.ID == app.ID:
		errs.add("app", "an app cannot be linked to itself")
	}
	if len(errs) > 0 {
		writeValidationError(w, errs)
		return
	}

	link, err := s.links.CreateLink(r.Context(), app, target, name, services)
	var missing *deploy.LinkServicesError
	var refused *deploy.LinkRefusedError
	switch {
	case errors.Is(err, store.ErrLinkNameTaken):
		writeValidationError(w, fieldErrors{"name": "the app already has a link with this name"})
		return
	case errors.Is(err, store.ErrLinkTargetSleeps):
		writeValidationError(w, fieldErrors{"app": "the app sleeps while it is not accessed, and a request over a link does not wake it; turn its idle sleep off and wake it first"})
		return
	case errors.Is(err, store.ErrNotFound):
		writeValidationError(w, fieldErrors{"app": "there is no app of this name"})
		return
	case errors.As(err, &missing):
		writeValidationError(w, fieldErrors{"services": missing.Error()})
		return
	case errors.As(err, &refused):
		writeJSON(w, http.StatusUnprocessableEntity, errorBody{Error: errorDetail{
			Code:    "link_refused",
			Message: refused.Error(),
			Details: map[string]any{"app": refused.Slug, "violations": refused.Violations},
		}})
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	s.recordLink(r, link, actLinkAdded)
	s.writeLinks(w, r, app, http.StatusCreated)
}

func (s *Server) handleDeleteLink(w http.ResponseWriter, r *http.Request) {
	app, ok := s.loadApp(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "link_not_found", "the app has no such link")
		return
	}
	link, err := s.links.DeleteLink(r.Context(), app, id)
	var notCut *deploy.LinkNotCutError
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "link_not_found", "the app has no such link")
		return
	case errors.As(err, &notCut):
		s.recordLink(r, link, actLinkRemoved)
		s.log.Error("cutting a deleted link failed", "app", app.Slug, "link", link.Name, "error", err)
		writeError(w, http.StatusInternalServerError, "link_not_cut",
			"the link is deleted, but its network could not be removed, so the apps may still reach each other; koroku tries again within 5 minutes")
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	s.recordLink(r, link, actLinkRemoved)
	s.writeLinks(w, r, app, http.StatusOK)
}

// recordLink records a change on both apps. Neither entry names the other
// app: its members need not know that it exists (ARCHITECTURE 10.7).
func (s *Server) recordLink(r *http.Request, l store.Link, action string) {
	s.recordActivity(r, l.AppID, action, map[string]any{"name": l.Name, "services": l.Services, "end": "caller"})
	s.recordActivity(r, l.TargetID, action, map[string]any{"end": "target"})
}

// checkLinkedSleep refuses idle sleep on an app that others reach over a
// link: those requests neither count as access nor wake it (ARCHITECTURE
// 8.4).
func (s *Server) checkLinkedSleep(ctx context.Context, before, after store.App, errs fieldErrors) error {
	if !after.IdleSleep || before.IdleSleep {
		return nil
	}
	links, err := s.store.ListLinksOf(ctx, after.ID)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(links, func(l store.Link) bool { return l.TargetID == after.ID }) {
		errs.add("idle_sleep", "another app is linked to this app, and requests over a link neither count as access nor wake it")
	}
	return nil
}
