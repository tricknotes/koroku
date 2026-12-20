package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRestoreDrillDaysDefaultAndUpdate(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	app := mustCreateApp(t, s, "blog")
	if app.RestoreDrillDays != 0 {
		t.Fatalf("default drill days = %d, want 0: scheduled drills are chosen, not given", app.RestoreDrillDays)
	}
	app.RestoreDrillDays = 7
	if err := s.UpdateApp(ctx, app, testNow); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetApp(ctx, "blog"); got.RestoreDrillDays != 7 {
		t.Errorf("drill days = %d, want 7", got.RestoreDrillDays)
	}
	app.RestoreDrillDays = 3
	if err := s.UpdateApp(ctx, app, testNow); err == nil {
		t.Error("3 days must be refused by the column's check")
	}
	if !ValidRestoreDrillDays(14) || ValidRestoreDrillDays(3) {
		t.Error("ValidRestoreDrillDays")
	}
}

func TestRestoreDrills(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	app := mustCreateApp(t, s, "blog")
	other := mustCreateApp(t, s, "shop")

	if last, err := s.LastRestoreDrillStart(ctx, app.ID); err != nil || last != nil {
		t.Fatalf("LastRestoreDrillStart before any drill = %v, %v", last, err)
	}
	first, err := s.StartRestoreDrill(ctx, app.ID, DrillTriggerManual, DrillScopeAll, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if first.Status != DrillRunning || first.FinishedAt != nil || first.Trigger != DrillTriggerManual {
		t.Errorf("started drill = %+v", first)
	}
	if latest, err := s.LatestFinishedRestoreDrill(ctx, app.ID); err != nil || latest != nil {
		t.Errorf("a running drill is not finished: %+v, %v", latest, err)
	}
	snap := testNow.Add(-time.Hour)
	targets := []DrillTarget{
		{Kind: "volume", Target: "uploads", SnapshotID: "4bba301e", SnapshotTime: &snap, Status: DrillSucceeded,
			Check: DrillCheckRestored, Bytes: 2048, Files: 3, Duration: 1500 * time.Millisecond},
		{Kind: "dump", Target: "db", SnapshotID: "77aa0011", SnapshotTime: &snap, Status: DrillWarning,
			Check: DrillCheckRead, Bytes: 100, Message: "read only"},
	}
	if err := s.FinishRestoreDrill(ctx, first.ID, "", targets, testNow.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRestoreDrill(ctx, first.ID, "", nil, testNow); !errors.Is(err, ErrNotFound) {
		t.Errorf("finishing twice = %v, want ErrNotFound", err)
	}
	got, err := s.GetRestoreDrill(ctx, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != DrillWarning || got.FinishedAt == nil || len(got.Targets) != 2 {
		t.Fatalf("finished drill = %+v", got)
	}
	vol := got.Targets[0]
	if vol.Kind != "volume" || vol.Check != DrillCheckRestored || vol.Bytes != 2048 || vol.Files != 3 ||
		vol.Duration != 1500*time.Millisecond || vol.SnapshotTime == nil || !vol.SnapshotTime.Equal(snap) {
		t.Errorf("volume target = %+v", vol)
	}
	if got.Targets[1].Message != "read only" {
		t.Errorf("dump target = %+v", got.Targets[1])
	}

	// A drill of one picked snapshot tells nothing of the other targets: it
	// neither stands for the app's latest result nor moves the schedule.
	picked, err := s.StartRestoreDrill(ctx, app.ID, DrillTriggerManual, DrillScopeSnapshot, testNow.Add(30*time.Minute))
	if err != nil || picked.Scope != DrillScopeSnapshot {
		t.Fatalf("drill of one snapshot = %+v, %v", picked, err)
	}
	if err := s.FinishRestoreDrill(ctx, picked.ID, "", targets[:1], testNow.Add(31*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if last, _ := s.LastRestoreDrillStart(ctx, app.ID); last == nil || !last.Equal(testNow) {
		t.Errorf("LastRestoreDrillStart after a drill of one snapshot = %v", last)
	}
	if latest, _ := s.LatestFinishedRestoreDrill(ctx, app.ID); latest == nil || latest.ID != first.ID {
		t.Errorf("latest finished after a drill of one snapshot = %+v", latest)
	}
	if _, err := s.StartRestoreDrill(ctx, app.ID, DrillTriggerManual, "some", testNow); err == nil {
		t.Error("an unknown scope was accepted")
	}

	second, _ := s.StartRestoreDrill(ctx, app.ID, DrillTriggerScheduled, DrillScopeAll, testNow.Add(time.Hour))
	if second.Actor != nil {
		t.Errorf("a scheduled drill has no actor: %+v", second.Actor)
	}
	if last, _ := s.LastRestoreDrillStart(ctx, app.ID); last == nil || !last.Equal(testNow.Add(time.Hour)) {
		t.Errorf("LastRestoreDrillStart = %v", last)
	}
	if latest, _ := s.LatestFinishedRestoreDrill(ctx, app.ID); latest == nil || latest.ID != first.ID {
		t.Errorf("latest finished = %+v", latest)
	}
	if _, err := s.StartRestoreDrill(ctx, other.ID, DrillTriggerScheduled, DrillScopeAll, testNow); err != nil {
		t.Fatal(err)
	}

	interrupted, err := s.FailInterruptedRestoreDrills(ctx, testNow.Add(2*time.Hour))
	if err != nil || len(interrupted) != 2 {
		t.Fatalf("FailInterruptedRestoreDrills = %+v, %v", interrupted, err)
	}
	got, _ = s.GetRestoreDrill(ctx, second.ID)
	if got.Status != DrillFailed || got.Error != DrillInterruptedError {
		t.Errorf("interrupted drill = %+v", got)
	}

	list, err := s.ListRestoreDrills(ctx, app.ID, 10)
	if err != nil || len(list) != 3 || list[0].ID != second.ID {
		t.Fatalf("ListRestoreDrills = %+v, %v", list, err)
	}
}

func TestRestoreDrillsArePruned(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	app := mustCreateApp(t, s, "blog")
	var firstID int64
	for i := range drillsKept + 3 {
		d, err := s.StartRestoreDrill(ctx, app.ID, DrillTriggerScheduled, DrillScopeAll, testNow.Add(time.Duration(i)*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			firstID = d.ID
		}
		if err := s.FinishRestoreDrill(ctx, d.ID, "", []DrillTarget{{Kind: "volume", Target: "data", Status: DrillSucceeded}}, testNow); err != nil {
			t.Fatal(err)
		}
	}
	list, _ := s.ListRestoreDrills(ctx, app.ID, 100)
	if len(list) != drillsKept {
		t.Errorf("kept %d drills, want %d", len(list), drillsKept)
	}
	if _, err := s.GetRestoreDrill(ctx, firstID); !errors.Is(err, ErrNotFound) {
		t.Errorf("the oldest drill = %v, want ErrNotFound", err)
	}
}

func TestWorstDrillStatus(t *testing.T) {
	cases := []struct {
		in   []string
		want string
	}{
		{nil, DrillSucceeded},
		{[]string{DrillSucceeded, DrillWarning}, DrillWarning},
		{[]string{DrillWarning, DrillFailed, DrillSucceeded}, DrillFailed},
	}
	for _, c := range cases {
		var targets []DrillTarget
		for _, st := range c.in {
			targets = append(targets, DrillTarget{Status: st})
		}
		if got := WorstDrillStatus(targets); got != c.want {
			t.Errorf("WorstDrillStatus(%v) = %s, want %s", c.in, got, c.want)
		}
	}
}
