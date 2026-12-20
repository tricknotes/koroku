package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/tricknotes/koroku/internal/store"
)

// Refusals of a restore drill (ARCHITECTURE 10.12).
var (
	// ErrNoBackups: the repository does not exist yet, so there is nothing
	// to restore.
	ErrNoBackups = errors.New("there is no backup yet")
	// ErrNothingToDrill: the app has no volume and no dump hook.
	ErrNothingToDrill = errors.New("the app has nothing to restore")
)

// Drills runs restore drills. The implementation maps its own errors to
// ErrBackupBusy, ErrSnapshotNotFound, ErrNoBackups and ErrNothingToDrill.
type Drills interface {
	// Start begins a manual drill of the app in the background; with
	// snapshotID only that snapshot is restored.
	Start(ctx context.Context, app store.App, snapshotID string) (store.RestoreDrill, error)
	// NextDrill is when the next scheduled drill of the app starts; nil
	// when its drills are off.
	NextDrill(app store.App, lastStart *time.Time, now time.Time) *time.Time
	// LogPath is the log file of a drill.
	LogPath(slug string, id int64) string
}

type drillTargetJSON struct {
	Kind         string     `json:"kind"`
	Target       string     `json:"target"`
	SnapshotID   string     `json:"snapshot_id"`
	SnapshotTime *time.Time `json:"snapshot_time"`
	Status       string     `json:"status"`
	Check        string     `json:"check"`
	Reason       string     `json:"reason"`
	Message      string     `json:"message"`
	Bytes        int64      `json:"bytes"`
	Files        int64      `json:"files"`
	DurationMs   int64      `json:"duration_ms"`
}

type restoreDrillJSON struct {
	ID         int64             `json:"id"`
	Trigger    string            `json:"trigger"`
	Scope      string            `json:"scope"`
	Status     string            `json:"status"`
	Error      string            `json:"error"`
	StartedAt  time.Time         `json:"started_at"`
	FinishedAt *time.Time        `json:"finished_at"`
	Actor      *actorJSON        `json:"actor"`
	Targets    []drillTargetJSON `json:"targets"`
}

func restoreDrillToJSON(d store.RestoreDrill) restoreDrillJSON {
	out := restoreDrillJSON{ID: d.ID, Trigger: d.Trigger, Scope: d.Scope, Status: d.Status, Error: d.Error,
		StartedAt: d.StartedAt, FinishedAt: d.FinishedAt, Actor: actorToJSON(d.Actor), Targets: []drillTargetJSON{}}
	for _, t := range d.Targets {
		out.Targets = append(out.Targets, drillTargetJSON{Kind: t.Kind, Target: t.Target, SnapshotID: t.SnapshotID,
			SnapshotTime: t.SnapshotTime, Status: t.Status, Check: t.Check, Reason: t.Reason, Message: t.Message,
			Bytes: t.Bytes, Files: t.Files, DurationMs: t.Duration.Milliseconds()})
	}
	return out
}

// restoreDrillsListed is how many drills the list shows.
const restoreDrillsListed = 20

// handleListRestoreDrills reports the drills of an app and when the next
// scheduled one is due (ARCHITECTURE 10.12).
func (s *Server) handleListRestoreDrills(w http.ResponseWriter, r *http.Request) {
	app, ok := s.loadApp(w, r)
	if !ok {
		return
	}
	drills, err := s.store.ListRestoreDrills(r.Context(), app.ID, restoreDrillsListed)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	last, err := s.store.LastRestoreDrillStart(r.Context(), app.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	configured := s.drills != nil && s.backups != nil
	var next *time.Time
	if configured {
		next = s.drills.NextDrill(app, last, s.clock.Now())
	}
	out := make([]restoreDrillJSON, 0, len(drills))
	for _, d := range drills {
		out = append(out, restoreDrillToJSON(d))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"configured": configured,
		"days":       app.RestoreDrillDays,
		"next_at":    next,
		// The scheduled drills have fallen behind: none for twice the
		// interval.
		"overdue": configured && drillOverdue(app, last, s.clock.Now()),
		"drills":  out,
	})
}

func drillOverdue(app store.App, last *time.Time, now time.Time) bool {
	if app.RestoreDrillDays <= 0 || last == nil {
		return false
	}
	return now.Sub(*last) > 2*time.Duration(app.RestoreDrillDays)*24*time.Hour
}

// handleStartRestoreDrill starts a manual drill.
func (s *Server) handleStartRestoreDrill(w http.ResponseWriter, r *http.Request) {
	app, ok := s.loadApp(w, r)
	if !ok {
		return
	}
	var in struct {
		SnapshotID string `json:"snapshot_id"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.SnapshotID != "" && !snapshotIDPattern.MatchString(in.SnapshotID) {
		writeValidationError(w, fieldErrors{"snapshot_id": "is not a snapshot ID"})
		return
	}
	if s.drills == nil || s.backups == nil {
		writeError(w, http.StatusServiceUnavailable, "not_configured", "backups are not configured")
		return
	}
	d, err := s.drills.Start(r.Context(), app, in.SnapshotID)
	switch {
	case errors.Is(err, ErrBackupBusy):
		writeError(w, http.StatusConflict, "busy", "a backup, a restore or another drill is in progress")
	case errors.Is(err, ErrSnapshotNotFound):
		writeError(w, http.StatusNotFound, "snapshot_not_found", "no such snapshot for this app")
	case errors.Is(err, ErrNoBackups):
		writeError(w, http.StatusConflict, "no_backups", "no backup has been taken yet")
	case errors.Is(err, ErrNothingToDrill):
		writeError(w, http.StatusUnprocessableEntity, "nothing_to_drill", "the app has no volume and no dump hook to restore")
	case err != nil:
		s.internalError(w, r, err)
	default:
		writeJSON(w, http.StatusAccepted, restoreDrillToJSON(d))
	}
}

// handleRestoreDrillLog streams the log of one drill of the app.
func (s *Server) handleRestoreDrillLog(w http.ResponseWriter, r *http.Request) {
	app, ok := s.loadApp(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusNotFound, "not_found", "no such drill")
		return
	}
	d, err := s.store.GetRestoreDrill(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) || (err == nil && d.AppID != app.ID) {
		writeError(w, http.StatusNotFound, "not_found", "no such drill")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if s.drills == nil {
		writeError(w, http.StatusServiceUnavailable, "not_configured", "backups are not configured")
		return
	}
	s.serveJobLog(w, r, s.drills.LogPath(app.Slug, d.ID), func(ctx context.Context) (string, bool, error) {
		current, err := s.store.GetRestoreDrill(ctx, d.ID)
		return current.Status, current.Status != store.DrillRunning, err
	})
}

type drillProblemJSON struct {
	App    string `json:"app"`
	Status string `json:"status"` // failed | warning
}

// drillProblems lists the apps the user can see whose latest drill of every
// target failed or warned (ARCHITECTURE 10.12).
func (s *Server) drillProblems(r *http.Request) ([]drillProblemJSON, error) {
	out := []drillProblemJSON{}
	if s.drills == nil {
		return out, nil
	}
	apps, err := s.store.ListApps(r.Context())
	if err != nil {
		return nil, err
	}
	var roles map[int64]string
	if a, _ := actorFrom(r); !a.Owner {
		if roles, err = s.store.RolesOf(r.Context(), a.UserID); err != nil {
			return nil, err
		}
	}
	for _, app := range apps {
		if roles != nil && roles[app.ID] == "" {
			continue
		}
		latest, err := s.store.LatestFinishedRestoreDrill(r.Context(), app.ID)
		if err != nil {
			return nil, err
		}
		if latest != nil && latest.Status != store.DrillSucceeded {
			out = append(out, drillProblemJSON{App: app.Slug, Status: latest.Status})
		}
	}
	return out, nil
}
