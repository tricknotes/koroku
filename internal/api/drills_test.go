package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tricknotes/koroku/internal/store"
)

// fakeDrills records drills without running anything.
type fakeDrills struct {
	store *store.Store
	err   error
	snaps []string
}

func (f *fakeDrills) Start(ctx context.Context, app store.App, snapshotID string) (store.RestoreDrill, error) {
	if f.err != nil {
		return store.RestoreDrill{}, f.err
	}
	f.snaps = append(f.snaps, snapshotID)
	return f.store.StartRestoreDrill(ctx, app.ID, store.DrillTriggerManual, store.DrillScopeAll, time.Date(2026, 11, 18, 3, 0, 0, 0, time.UTC))
}

func (f *fakeDrills) NextDrill(app store.App, last *time.Time, now time.Time) *time.Time {
	if app.RestoreDrillDays == 0 {
		return nil
	}
	next := now.Add(time.Hour)
	return &next
}

func (f *fakeDrills) LogPath(slug string, id int64) string { return "/nonexistent/" + slug }

type drillListResponse struct {
	Configured bool               `json:"configured"`
	Days       int                `json:"days"`
	NextAt     *time.Time         `json:"next_at"`
	Overdue    bool               `json:"overdue"`
	Drills     []restoreDrillJSON `json:"drills"`
}

func TestRestoreDrillsAPI(t *testing.T) {
	f := newRoleFixture(t)
	drills := &fakeDrills{store: f.srv.store}
	f.srv.backups = &fakeBackups{store: f.srv.store}
	f.srv.drills = drills

	// Starting needs the manage role.
	if rec := f.as[deployerID].do(http.MethodPost, "/api/apps/blog/restore-drills", `{}`, originHeader); rec.Code != http.StatusForbidden {
		t.Errorf("deployer start = %d", rec.Code)
	}
	rec := f.as[managerID].do(http.MethodPost, "/api/apps/blog/restore-drills", `{"snapshot_id":"4bba301e"}`, originHeader)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("manager start = %d %s", rec.Code, rec.Body)
	}
	started := decode[restoreDrillJSON](t, rec)
	if started.Status != store.DrillRunning || started.Actor == nil || started.Actor.Login != "max" {
		t.Errorf("started = %+v", started)
	}
	if len(drills.snaps) != 1 || drills.snaps[0] != "4bba301e" {
		t.Errorf("snapshots = %v", drills.snaps)
	}
	if rec := f.as[managerID].do(http.MethodPost, "/api/apps/blog/restore-drills", `{"snapshot_id":"latest"}`, originHeader); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("malformed snapshot = %d", rec.Code)
	}

	snap := f.clk.Now().Add(-time.Hour)
	if err := f.srv.store.FinishRestoreDrill(context.Background(), started.ID, "", []store.DrillTarget{
		{Kind: "dump", Target: "db", SnapshotID: "4bba301e", SnapshotTime: &snap, Status: store.DrillFailed,
			Reason: store.DrillReasonError, Message: "the load hook failed"},
	}, f.clk.Now()); err != nil {
		t.Fatal(err)
	}

	// Scheduled drills are off until the app's interval is chosen.
	list := decode[drillListResponse](t, f.as[viewerID].do(http.MethodGet, "/api/apps/blog/restore-drills", "", nil))
	if !list.Configured || list.Days != 0 || list.NextAt != nil || len(list.Drills) != 1 {
		t.Fatalf("list of an app that chose no interval = %+v", list)
	}
	if rec := f.owner.do(http.MethodPatch, "/api/apps/blog", `{"restore_drill_days":7}`, originHeader); rec.Code != http.StatusOK {
		t.Fatalf("choosing an interval = %d %s", rec.Code, rec.Body)
	}
	list = decode[drillListResponse](t, f.as[viewerID].do(http.MethodGet, "/api/apps/blog/restore-drills", "", nil))
	if list.Days != 7 || list.NextAt == nil || len(list.Drills) != 1 {
		t.Fatalf("list = %+v", list)
	}
	got := list.Drills[0]
	if got.Status != store.DrillFailed || len(got.Targets) != 1 || got.Targets[0].Reason != store.DrillReasonError {
		t.Errorf("drill = %+v", got)
	}
	if rec := f.as[strangerID].do(http.MethodGet, "/api/apps/blog/restore-drills", "", nil); rec.Code != http.StatusNotFound {
		t.Errorf("stranger list = %d", rec.Code)
	}

	// The failure shows in the overview for those who may see the app.
	type overview struct {
		DrillProblems []drillProblemJSON `json:"drill_problems"`
	}
	owner := decode[overview](t, f.owner.do(http.MethodGet, "/api/backups", "", nil))
	if len(owner.DrillProblems) != 1 || owner.DrillProblems[0].App != "blog" || owner.DrillProblems[0].Status != store.DrillFailed {
		t.Errorf("owner overview = %+v", owner)
	}
	stranger := decode[overview](t, f.as[strangerID].do(http.MethodGet, "/api/backups", "", nil))
	if len(stranger.DrillProblems) != 0 {
		t.Errorf("stranger overview = %+v", stranger)
	}

	// The log of another app's drill is not found.
	if rec := f.as[strangerID].do(http.MethodGet, "/api/apps/shop/restore-drills/"+strconv.FormatInt(started.ID, 10)+"/log?format=text", "", nil); rec.Code != http.StatusNotFound {
		t.Errorf("log of another app's drill = %d", rec.Code)
	}

	// Refusals of the service map to their codes.
	for err, want := range map[error]struct {
		status int
		code   string
	}{
		ErrBackupBusy:       {http.StatusConflict, "busy"},
		ErrSnapshotNotFound: {http.StatusNotFound, "snapshot_not_found"},
		ErrNoBackups:        {http.StatusConflict, "no_backups"},
		ErrNothingToDrill:   {http.StatusUnprocessableEntity, "nothing_to_drill"},
	} {
		drills.err = err
		rec := f.owner.do(http.MethodPost, "/api/apps/blog/restore-drills", `{}`, originHeader)
		if rec.Code != want.status || !strings.Contains(rec.Body.String(), `"`+want.code+`"`) {
			t.Errorf("%v: %d %s, want %d %s", err, rec.Code, rec.Body, want.status, want.code)
		}
	}
}

func TestRestoreDrillDaysSetting(t *testing.T) {
	f := newRoleFixture(t)
	rec := f.owner.do(http.MethodPatch, "/api/apps/blog", `{"restore_drill_days":14}`, originHeader)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch = %d %s", rec.Code, rec.Body)
	}
	var app map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &app); err != nil {
		t.Fatal(err)
	}
	if app["restore_drill_days"] != float64(14) {
		t.Errorf("restore_drill_days = %v", app["restore_drill_days"])
	}
	rec = f.owner.do(http.MethodPatch, "/api/apps/blog", `{"restore_drill_days":3}`, originHeader)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "restore_drill_days") {
		t.Errorf("invalid days = %d %s", rec.Code, rec.Body)
	}
}

func TestRestoreDrillsWithoutBackups(t *testing.T) {
	f := newRoleFixture(t)
	list := decode[drillListResponse](t, f.owner.do(http.MethodGet, "/api/apps/blog/restore-drills", "", nil))
	if list.Configured || list.NextAt != nil || list.Drills == nil {
		t.Errorf("list = %+v", list)
	}
	if rec := f.owner.do(http.MethodPost, "/api/apps/blog/restore-drills", `{}`, originHeader); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("start = %d", rec.Code)
	}
}
