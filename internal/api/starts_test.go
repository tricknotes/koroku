package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/tricknotes/koroku/internal/store"
)

type startsBody struct {
	Starts            []korokuStartJSON `json:"starts"`
	UnexpectedRestart *korokuStartJSON  `json:"unexpected_restart"`
}

func TestSystemListsKorokuStarts(t *testing.T) {
	f := newRoleFixture(t)
	ctx := context.Background()
	now := f.clk.Now()
	stopped := now.Add(-2*time.Hour - time.Minute)
	for _, st := range []store.KorokuStart{
		{StartedAt: now.Add(-48 * time.Hour), Version: "v1", PreviousEnd: store.EndFirst},
		{StartedAt: now.Add(-30 * time.Hour), Version: "v1", PreviousEnd: store.EndCrashed},
		{StartedAt: now.Add(-2 * time.Hour), Version: "v1", PreviousEnd: store.EndWatchdog, ExitRecorded: true,
			Result: "watchdog", ExitCode: "dumped", ExitStatus: "ABRT", StoppedAt: &stopped},
		{StartedAt: now.Add(-time.Hour), Version: "v2", PreviousEnd: store.EndStopped, ExitRecorded: true, Result: "success"},
	} {
		if err := f.srv.store.RecordKorokuStart(ctx, st); err != nil {
			t.Fatal(err)
		}
	}

	var owner startsBody
	rec := f.owner.do(http.MethodGet, "/api/system", "", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &owner); err != nil {
		t.Fatal(err)
	}
	if len(owner.Starts) != 4 || owner.Starts[0].PreviousEnd != store.EndStopped || owner.Starts[0].Unexpected {
		t.Fatalf("owner starts: %s", rec.Body)
	}
	w := owner.Starts[1]
	if !w.Unexpected || w.ExitStatus != "ABRT" || w.StoppedAt == nil {
		t.Errorf("watchdog start: %+v", w)
	}
	// The crash 30 hours ago is past the window; the watchdog is not.
	if owner.UnexpectedRestart == nil || owner.UnexpectedRestart.PreviousEnd != store.EndWatchdog {
		t.Errorf("unexpected restart: %+v", owner.UnexpectedRestart)
	}

	var member startsBody
	rec = f.as[viewerID].do(http.MethodGet, "/api/system", "", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &member); err != nil {
		t.Fatal(err)
	}
	if member.Starts != nil {
		t.Errorf("a member got the list: %s", rec.Body)
	}
	if member.UnexpectedRestart == nil || member.UnexpectedRestart.PreviousEnd != store.EndWatchdog {
		t.Errorf("a member must see the warning: %s", rec.Body)
	}

	f.clk.Advance(23 * time.Hour)
	rec = f.owner.do(http.MethodGet, "/api/system", "", nil)
	var later startsBody
	if err := json.Unmarshal(rec.Body.Bytes(), &later); err != nil {
		t.Fatal(err)
	}
	if later.UnexpectedRestart != nil {
		t.Errorf("after a day: %+v", later.UnexpectedRestart)
	}
}
