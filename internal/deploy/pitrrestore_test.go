package deploy

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tricknotes/koroku/internal/runner"
	"github.com/tricknotes/koroku/internal/store"
)

const pitrDataDir = "/var/lib/postgresql/data"

type fakePITRSnapshots struct{ baseErr error }

func (f fakePITRSnapshots) WriteBase(_ context.Context, _ store.App, _ string, w io.Writer) error {
	if f.baseErr != nil {
		return f.baseErr
	}
	_, err := io.WriteString(w, "base backup")
	return err
}

func (fakePITRSnapshots) WriteWAL(context.Context, store.App, string, io.Writer) error { return nil }

// pitrHarness is a deployed app whose database is ready for point-in-time
// recovery. The fake runner plays the one-off containers of a restore: the
// copy of the data directory writes one file into the directory mounted as
// the trash.
type pitrHarness struct {
	*harness
	app      store.App
	trashDir string

	scriptsMu sync.Mutex
	// copyErr fails the copy of the data directory after it wrote a part.
	copyErr error
	// scripts are the scripts of the one-off containers, in order, each
	// with the host directory mounted as the trash.
	scripts []pitrScript
}

type pitrScript struct{ trash, script string }

func newPITRHarness(t *testing.T, snapshots fakePITRSnapshots) *pitrHarness {
	t.Helper()
	p := &pitrHarness{trashDir: filepath.Join(t.TempDir(), "restore-trash")}
	p.harness = newHarness(t, func(o *Options) {
		o.PITRSnapshots = snapshots
		o.TrashDir = p.trashDir
	})
	ctx := context.Background()
	p.createApp("blog")
	p.start()
	if d := p.deploy("blog", strings.Repeat("a", 40)); d.Status != store.StatusSucceeded {
		t.Fatalf("deployment = %+v\n%s", d, p.log("blog", d.ID))
	}
	app, err := p.store.GetApp(ctx, "blog")
	if err != nil {
		t.Fatal(err)
	}
	app.PITRService = "db"
	if err := p.store.UpdateApp(ctx, app, p.clock.Now()); err != nil {
		t.Fatal(err)
	}
	now := p.clock.Now()
	if err := p.store.PutPITRState(ctx, store.PITRState{AppID: app.ID, Service: "db", Status: store.PITRReady,
		DataDirectory: pitrDataDir, ServerVersionNum: 170010, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.store.AddPITRBase(ctx, store.PITRBase{AppID: app.ID, Service: "db", SnapshotID: strings.Repeat("b", 64),
		StartedAt: now.Add(-2 * time.Hour), FinishedAt: now.Add(-2*time.Hour + time.Minute),
		StartSegment: "000000010000000000000002", Timeline: 1, ServerVersionNum: 170010}); err != nil {
		t.Fatal(err)
	}
	if p.app, err = p.store.GetApp(ctx, "blog"); err != nil {
		t.Fatal(err)
	}
	p.onCompose = p.playOneOff
	p.runner.Reset()
	return p
}

func (p *pitrHarness) playOneOff(_ context.Context, sub string, cmd runner.Cmd) error {
	if sub != "run" {
		return nil
	}
	if cmd.Stdin != nil {
		_, _ = io.Copy(io.Discard, cmd.Stdin)
	}
	var s pitrScript
	for i, arg := range cmd.Args {
		switch {
		case arg == "--volume" && strings.HasSuffix(cmd.Args[i+1], ":"+trashMount):
			s.trash = strings.TrimSuffix(cmd.Args[i+1], ":"+trashMount)
		case arg == "-c":
			s.script = cmd.Args[i+1]
		}
	}
	p.scriptsMu.Lock()
	defer p.scriptsMu.Unlock()
	p.scripts = append(p.scripts, s)
	if strings.Contains(s.script, `cp -a "$1/." `+trashMount) {
		if err := os.WriteFile(filepath.Join(s.trash, "PG_VERSION"), []byte("17\n"), 0o600); err != nil {
			return err
		}
		return p.copyErr
	}
	return nil
}

func (p *pitrHarness) restore() (store.PITRRestore, string) {
	p.t.Helper()
	ctx := context.Background()
	started, err := p.engine.StartPITRRestore(ctx, p.app, p.clock.Now().Add(-time.Hour))
	if err != nil {
		p.t.Fatalf("StartPITRRestore: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		r, err := p.store.GetPITRRestore(ctx, started.ID)
		if err != nil {
			p.t.Fatal(err)
		}
		if r.Status != "running" {
			p.waitOpsIdle()
			log, err := os.ReadFile(p.engine.PITRRestoreLogPath("blog", r.ID))
			if err != nil {
				p.t.Fatal(err)
			}
			return r, string(log)
		}
		time.Sleep(5 * time.Millisecond)
	}
	p.t.Fatalf("restore %d did not finish", started.ID)
	return store.PITRRestore{}, ""
}

// waitOpsIdle waits until the restore released the app's operation lock:
// the record is finished before the log is closed.
func (p *pitrHarness) waitOpsIdle() {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		release, err := p.engine.beginOp(context.Background(), p.app, "test")
		if err == nil {
			release()
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// emptied reports the trash directories mounted by the scripts that delete
// the contents of the data directory.
func (p *pitrHarness) emptied() []string {
	p.scriptsMu.Lock()
	defer p.scriptsMu.Unlock()
	var mounts []string
	for _, s := range p.scripts {
		if strings.Contains(s.script, "-delete") {
			mounts = append(mounts, s.trash)
		}
	}
	return mounts
}

func TestPITRRestoreLeavesTheDataDirectoryWhenTheCopyAsideFails(t *testing.T) {
	p := newPITRHarness(t, fakePITRSnapshots{})
	p.copyErr = errors.New("cp: write error: No space left on device")

	got, log := p.restore()
	if got.Status != store.CopyFailed || !strings.Contains(got.Error, "copy the data directory aside") {
		t.Fatalf("restore = %+v\n%s", got, log)
	}
	// Nothing may delete from the data directory, and nothing may be copied
	// back over it: the copy in the trash is not complete.
	if mounts := p.emptied(); len(mounts) != 0 {
		t.Errorf("the data directory was emptied (trash mounts %v)\n%s", mounts, log)
	}
	for _, s := range p.scripts {
		if strings.Contains(s.script, "cp -a "+trashMount) {
			t.Errorf("the incomplete copy was put back: %q", s.script)
		}
	}
	entries, err := os.ReadDir(p.trashDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("the trash keeps %v after a failed copy", entries)
	}
	if !strings.Contains(log, "The data directory was not changed.") || strings.Contains(log, "Put the data before the restore back.") {
		t.Errorf("log:\n%s", log)
	}
	if !slices.Contains(p.dockerCalls(), "up") {
		t.Errorf("the app was not started again: %v", p.dockerCalls())
	}
	app, err := p.store.GetApp(context.Background(), "blog")
	if err != nil {
		t.Fatal(err)
	}
	if app.DesiredState != store.DesiredRunning {
		t.Errorf("desired state = %s", app.DesiredState)
	}
}

func TestPITRRestorePutsTheCompleteCopyBackWhenALaterStepFails(t *testing.T) {
	p := newPITRHarness(t, fakePITRSnapshots{baseErr: errors.New("restic: snapshot not found")})

	got, log := p.restore()
	if got.Status != store.CopyFailed || !strings.Contains(got.Error, "unpack the base backup") {
		t.Fatalf("restore = %+v\n%s", got, log)
	}
	// The data directory is emptied once after the copy and once to put the
	// copy back, both times with the complete copy mounted.
	if mounts := p.emptied(); !slices.Equal(mounts, []string{got.TrashPath, got.TrashPath}) {
		t.Errorf("trash mounts of the deleting scripts = %v, want %s twice", mounts, got.TrashPath)
	}
	if last := p.scripts[len(p.scripts)-1].script; !strings.Contains(last, "cp -a "+trashMount) {
		t.Errorf("last script = %q, want the copy back", last)
	}
	if _, err := os.Stat(filepath.Join(got.TrashPath, "PG_VERSION")); err != nil {
		t.Errorf("the copy is not at the trash path: %v", err)
	}
	if _, err := os.Stat(partialTrash(got.TrashPath)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the copy in progress is still there: %v", err)
	}
	if !strings.Contains(log, "Put the data before the restore back.") {
		t.Errorf("log:\n%s", log)
	}
}

func TestInterruptedPITRRestoreDuringTheCopyDropsThePartialCopy(t *testing.T) {
	p := newPITRHarness(t, fakePITRSnapshots{})
	ctx := context.Background()
	for _, tc := range []struct {
		name     string
		complete bool
		want     string
	}{
		{name: "copy in progress", want: "the data directory was not changed"},
		{name: "copy complete", complete: true, want: "the data before the restore is in "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record, err := p.store.StartPITRRestore(ctx, p.app, p.clock.Now().Add(-time.Hour), p.clock.Now())
			if err != nil {
				t.Fatal(err)
			}
			trash := filepath.Join(p.trashDir, "blog-pitr-20261118T030000Z")
			if err := p.store.SetPITRRestoreDetails(ctx, record.ID, strings.Repeat("b", 64), trash); err != nil {
				t.Fatal(err)
			}
			dir := partialTrash(trash)
			if tc.complete {
				dir = trash
			}
			if err := os.MkdirAll(filepath.Join(dir, "base"), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(p.trashDir) })

			p.engine.failInterruptedPITRRestores(ctx, p.clock.Now())

			if _, err := os.Stat(partialTrash(trash)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the partial copy is still there: %v", err)
			}
			if _, err := os.Stat(trash); tc.complete != (err == nil) {
				t.Errorf("trash: %v", err)
			}
			log, err := os.ReadFile(p.engine.PITRRestoreLogPath("blog", record.ID))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(log), tc.want) {
				t.Errorf("log = %s, want %q", log, tc.want)
			}
		})
	}
}
