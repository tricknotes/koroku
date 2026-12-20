package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"
)

// Triggers, statuses and checks of a restore drill (ARCHITECTURE 10.12).
const (
	DrillTriggerScheduled = "scheduled"
	DrillTriggerManual    = "manual"

	DrillRunning   = "running"
	DrillSucceeded = "succeeded"
	DrillWarning   = "warning"
	DrillFailed    = "failed"

	// DrillCheckRestored: a volume snapshot was written out and verified.
	DrillCheckRestored = "restored"
	// DrillCheckLoaded: a dump was loaded by the load hook in an isolated
	// project.
	DrillCheckLoaded = "loaded"
	// DrillCheckRead: a dump was read out of the repository, and nothing
	// more.
	DrillCheckRead = "read"
)

// DefaultRestoreDrillDays is the drill interval of an app that has not
// chosen one.
const DefaultRestoreDrillDays = 7

// AllowedRestoreDrillDays are the values of App.RestoreDrillDays; 0 turns
// the scheduled drills off.
var AllowedRestoreDrillDays = []int{0, 1, 7, 14, 30}

// DrillInterruptedError is recorded on drills that were running when koroku
// stopped.
const DrillInterruptedError = "interrupted: koroku restarted while the drill was running"

// drillsKept is how many drills of one app are kept.
const drillsKept = 50

// What a drill restores.
const (
	// DrillScopeAll is the newest snapshot of every target of the app.
	DrillScopeAll = "all"
	// DrillScopeSnapshot is one snapshot the user picked. Such a drill
	// tells nothing of the other targets, so the schedule and the warnings
	// do not count it (ARCHITECTURE 10.12).
	DrillScopeSnapshot = "snapshot"
)

// RestoreDrill is one restore drill of an app.
type RestoreDrill struct {
	ID         int64
	AppID      int64
	Trigger    string
	Scope      string
	Status     string
	Error      string
	StartedAt  time.Time
	FinishedAt *time.Time
	// Actor is who started a manual drill; nil for scheduled ones.
	Actor   *Actor
	Targets []DrillTarget
}

// DrillTarget is the outcome of one target of a drill.
type DrillTarget struct {
	Kind         string // volume | dump
	Target       string
	SnapshotID   string
	SnapshotTime *time.Time
	Status       string // succeeded | warning | failed
	Check        string // restored | loaded | read | ""
	Bytes        int64
	Files        int64
	Duration     time.Duration
	// Reason is one of the DrillReason values, or "" when the target was
	// restored as far as it can be.
	Reason  string
	Message string
}

// Why a drill target was not simply restored (ARCHITECTURE 10.12).
const (
	DrillReasonNoSnapshot  = "no_snapshot"
	DrillReasonStale       = "stale"
	DrillReasonDisk        = "disk"
	DrillReasonMemory      = "memory"
	DrillReasonNoLoadHook  = "no_load_hook"
	DrillReasonNotDeployed = "not_deployed"
	DrillReasonUnsupported = "unsupported"
	DrillReasonError       = "error"
)

// WorstDrillStatus is the status of a drill made of these targets: failed
// over warning over succeeded.
func WorstDrillStatus(targets []DrillTarget) string {
	status := DrillSucceeded
	for _, t := range targets {
		switch t.Status {
		case DrillFailed:
			return DrillFailed
		case DrillWarning:
			status = DrillWarning
		}
	}
	return status
}

const drillColumns = `id, app_id, trigger, scope, status, error, started_at, finished_at, actor_user_id, actor_login`

func scanDrill(row rowScanner) (RestoreDrill, error) {
	var (
		d        RestoreDrill
		started  int64
		finished sql.NullInt64
		actorID  sql.NullInt64
		actor    string
	)
	err := row.Scan(&d.ID, &d.AppID, &d.Trigger, &d.Scope, &d.Status, &d.Error, &started, &finished, &actorID, &actor)
	if errors.Is(err, sql.ErrNoRows) {
		return RestoreDrill{}, ErrNotFound
	}
	if err != nil {
		return RestoreDrill{}, fmt.Errorf("scan restore drill: %w", err)
	}
	d.StartedAt = fromMillis(started)
	d.FinishedAt = fromNullMillis(finished)
	d.Actor = actorFromColumns(actorID, actor)
	return d, nil
}

// StartRestoreDrill records the beginning of a drill of the app. The actor
// of ctx is kept for a manual drill.
func (s *Store) StartRestoreDrill(ctx context.Context, appID int64, trigger, scope string, now time.Time) (RestoreDrill, error) {
	if trigger != DrillTriggerScheduled && trigger != DrillTriggerManual {
		return RestoreDrill{}, fmt.Errorf("unknown drill trigger %q", trigger)
	}
	if scope != DrillScopeAll && scope != DrillScopeSnapshot {
		return RestoreDrill{}, fmt.Errorf("unknown drill scope %q", scope)
	}
	actorID, actorLogin := sql.NullInt64{}, ""
	if trigger == DrillTriggerManual {
		actorID, actorLogin = actorColumns(ctx)
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO restore_drills (app_id, trigger, scope, status, started_at, actor_user_id, actor_login)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		appID, trigger, scope, DrillRunning, toMillis(now), actorID, actorLogin)
	if err != nil {
		return RestoreDrill{}, fmt.Errorf("start restore drill: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return RestoreDrill{}, fmt.Errorf("start restore drill: %w", err)
	}
	return s.GetRestoreDrill(ctx, id)
}

// FinishRestoreDrill records the outcome of a running drill and its
// targets, and drops the oldest drills of the app beyond the ones kept.
// The status is the worst of the targets, or failed when errMsg is set.
func (s *Store) FinishRestoreDrill(ctx context.Context, id int64, errMsg string, targets []DrillTarget, now time.Time) error {
	status := WorstDrillStatus(targets)
	if errMsg != "" {
		status = DrillFailed
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("finish restore drill: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var appID int64
	err = tx.QueryRowContext(ctx, `SELECT app_id FROM restore_drills WHERE id = ? AND status = ?`, id, DrillRunning).Scan(&appID)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("finish restore drill %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return fmt.Errorf("finish restore drill: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE restore_drills SET status = ?, error = ?, finished_at = ? WHERE id = ?`,
		status, errMsg, toMillis(now), id); err != nil {
		return fmt.Errorf("finish restore drill: %w", err)
	}
	for i, t := range targets {
		var snapTime sql.NullInt64
		if t.SnapshotTime != nil {
			snapTime = sql.NullInt64{Int64: toMillis(*t.SnapshotTime), Valid: true}
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO restore_drill_targets (drill_id, position, kind, target, snapshot_id, snapshot_time,
				status, check_level, bytes, files, duration_ms, reason, message)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, i, t.Kind, t.Target, t.SnapshotID, snapTime, t.Status, t.Check, t.Bytes, t.Files,
			t.Duration.Milliseconds(), t.Reason, t.Message); err != nil {
			return fmt.Errorf("record restore drill target %s %s: %w", t.Kind, t.Target, err)
		}
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM restore_drills WHERE app_id = ? AND status != ? AND id NOT IN (
			SELECT id FROM restore_drills WHERE app_id = ? ORDER BY id DESC LIMIT ?)`,
		appID, DrillRunning, appID, drillsKept); err != nil {
		return fmt.Errorf("prune restore drills: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("finish restore drill: %w", err)
	}
	return nil
}

// GetRestoreDrill returns one drill with its targets.
func (s *Store) GetRestoreDrill(ctx context.Context, id int64) (RestoreDrill, error) {
	d, err := scanDrill(s.ro.QueryRowContext(ctx, `SELECT `+drillColumns+` FROM restore_drills WHERE id = ?`, id))
	if err != nil {
		return RestoreDrill{}, err
	}
	drills := []RestoreDrill{d}
	if err := s.loadDrillTargets(ctx, drills); err != nil {
		return RestoreDrill{}, err
	}
	return drills[0], nil
}

// ListRestoreDrills returns the newest drills of the app, with their
// targets.
func (s *Store) ListRestoreDrills(ctx context.Context, appID int64, limit int) ([]RestoreDrill, error) {
	rows, err := s.ro.QueryContext(ctx,
		`SELECT `+drillColumns+` FROM restore_drills WHERE app_id = ? ORDER BY id DESC LIMIT ?`, appID, limit)
	if err != nil {
		return nil, fmt.Errorf("list restore drills: %w", err)
	}
	var out []RestoreDrill
	for rows.Next() {
		d, err := scanDrill(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		out = append(out, d)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("list restore drills: %w", err)
	}
	if err := s.loadDrillTargets(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// LatestFinishedRestoreDrill returns the newest finished drill of every
// target of the app, or nil when it has none. It is what tells whether the
// app's backups can be restored.
func (s *Store) LatestFinishedRestoreDrill(ctx context.Context, appID int64) (*RestoreDrill, error) {
	d, err := scanDrill(s.ro.QueryRowContext(ctx,
		`SELECT `+drillColumns+` FROM restore_drills WHERE app_id = ? AND scope = ? AND status != ? ORDER BY id DESC LIMIT 1`,
		appID, DrillScopeAll, DrillRunning))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	drills := []RestoreDrill{d}
	if err := s.loadDrillTargets(ctx, drills); err != nil {
		return nil, err
	}
	return &drills[0], nil
}

// LastRestoreDrillStart returns when the newest drill of every target of
// the app started, running or not; nil when it never had one. The scheduler
// counts the days to the next drill from it.
func (s *Store) LastRestoreDrillStart(ctx context.Context, appID int64) (*time.Time, error) {
	var started sql.NullInt64
	err := s.ro.QueryRowContext(ctx, `SELECT MAX(started_at) FROM restore_drills WHERE app_id = ? AND scope = ?`, appID, DrillScopeAll).Scan(&started)
	if err != nil {
		return nil, fmt.Errorf("last restore drill: %w", err)
	}
	return fromNullMillis(started), nil
}

// FailInterruptedRestoreDrills marks drills left running by a previous
// process as failed and returns them. It is called once at startup.
func (s *Store) FailInterruptedRestoreDrills(ctx context.Context, now time.Time) ([]RestoreDrill, error) {
	rows, err := s.ro.QueryContext(ctx, `SELECT `+drillColumns+` FROM restore_drills WHERE status = ? ORDER BY id`, DrillRunning)
	if err != nil {
		return nil, fmt.Errorf("fail interrupted restore drills: %w", err)
	}
	var drills []RestoreDrill
	for rows.Next() {
		d, err := scanDrill(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		drills = append(drills, d)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("fail interrupted restore drills: %w", err)
	}
	for _, d := range drills {
		if err := s.FinishRestoreDrill(ctx, d.ID, DrillInterruptedError, nil, now); err != nil {
			return nil, err
		}
	}
	return drills, nil
}

func (s *Store) loadDrillTargets(ctx context.Context, drills []RestoreDrill) error {
	for i := range drills {
		rows, err := s.ro.QueryContext(ctx,
			`SELECT kind, target, snapshot_id, snapshot_time, status, check_level, bytes, files, duration_ms, reason, message
			 FROM restore_drill_targets WHERE drill_id = ? ORDER BY position`, drills[i].ID)
		if err != nil {
			return fmt.Errorf("list restore drill targets: %w", err)
		}
		targets := []DrillTarget{}
		for rows.Next() {
			var (
				t        DrillTarget
				snapTime sql.NullInt64
				ms       int64
			)
			if err := rows.Scan(&t.Kind, &t.Target, &t.SnapshotID, &snapTime, &t.Status, &t.Check,
				&t.Bytes, &t.Files, &ms, &t.Reason, &t.Message); err != nil {
				_ = rows.Close()
				return fmt.Errorf("scan restore drill target: %w", err)
			}
			t.SnapshotTime = fromNullMillis(snapTime)
			t.Duration = time.Duration(ms) * time.Millisecond
			targets = append(targets, t)
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("list restore drill targets: %w", err)
		}
		drills[i].Targets = targets
	}
	return nil
}

// ValidRestoreDrillDays reports whether days is one of
// AllowedRestoreDrillDays.
func ValidRestoreDrillDays(days int) bool {
	return slices.Contains(AllowedRestoreDrillDays, days)
}
