package backup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tricknotes/koroku/internal/runner"
)

const (
	testDrillKey    = "AKIDREADONLY00000001"
	testDrillSecret = "read-only-secret-00000001"
)

func TestDrillRestoresVolumeIntoDirectory(t *testing.T) {
	e := newEnv(t)
	rec := e.host.addRecord(testNow, "/", "app:blog", "kind:volume", "target:uploads")
	e.host.set("restic restore", func(_ context.Context, cmd runner.Cmd) (string, error) {
		target := cmd.Args[slices.Index(cmd.Args, "--target")+1]
		writeFiles(t, target, map[string]string{"a.txt": "hello", "dir/b.txt": "world!"})
		return "", nil
	})
	drill, err := e.m.BeginDrill(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer drill.Close()
	if st := e.m.State(); !st.Busy || st.Operation != OpDrill {
		t.Errorf("state during a drill = %+v", st)
	}
	if _, err := e.m.Start(context.Background(), TriggerManual); !errors.Is(err, ErrBusy) {
		t.Errorf("a backup during a drill = %v, want ErrBusy", err)
	}

	dir := filepath.Join(t.TempDir(), "uploads")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	check, err := drill.RestoreVolume(context.Background(), blog, rec.ShortID, dir)
	if err != nil {
		t.Fatal(err)
	}
	if check.Files != 2 || check.Bytes != int64(len("hello")+len("world!")) {
		t.Errorf("check = %+v", check)
	}
	assertLines(t, "restore", e.host.calls("restic restore"), []string{
		"restic restore --retry-lock 1m0s --verify --target " + dir + " " + rec.ID,
	})
	e.assertCleanCommands()

	drill.Close()
	drill.Close()
	if e.m.State().Busy {
		t.Error("the repository is still held after Close")
	}
}

// A drill only reads, and a backup that is a step of a deployment, a
// database copy or point-in-time recovery only adds: they go on together,
// in either order. Everything else waits for the drill, and the drill for it.
func TestDrillAndStepBackupsHoldTheRepositoryTogether(t *testing.T) {
	e := newEnv(t)
	for _, trigger := range []Trigger{TriggerPreDeploy, TriggerPreCopy, TriggerPITR} {
		drill, err := e.m.begin(OpDrill, "")
		if err != nil {
			t.Fatal(err)
		}
		run, err := e.m.begin(OpRun, trigger)
		if err != nil {
			t.Fatalf("a %s backup during a drill = %v", trigger, err)
		}
		if st := e.m.State(); !st.Running() || st.Trigger != trigger {
			t.Errorf("state during a drill and a %s backup = %+v", trigger, st)
		}
		if _, err := e.m.begin(OpDrill, ""); !errors.Is(err, ErrBusy) {
			t.Errorf("a second drill = %v, want ErrBusy", err)
		}
		if _, err := e.m.begin(OpRun, TriggerPreDeploy); !errors.Is(err, ErrBusy) {
			t.Errorf("a second backup = %v, want ErrBusy", err)
		}
		drill()
		if st := e.m.State(); !st.Running() {
			t.Errorf("state after the drill = %+v", st)
		}
		// The other order: the drill begins while the backup runs.
		drill, err = e.m.begin(OpDrill, "")
		if err != nil {
			t.Fatalf("a drill during a %s backup = %v", trigger, err)
		}
		run()
		if st := e.m.State(); !st.Busy || st.Operation != OpDrill {
			t.Errorf("state after the backup = %+v", st)
		}
		drill()
		if st := e.m.State(); st.Busy {
			t.Errorf("state at the end = %+v", st)
		}
	}
	for _, c := range []struct {
		op      Operation
		trigger Trigger
	}{{OpRun, TriggerScheduled}, {OpRun, TriggerManual}, {OpRun, TriggerInterval}, {OpRestore, ""}, {OpMaintenance, ""}} {
		drill, err := e.m.begin(OpDrill, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.m.begin(c.op, c.trigger); !errors.Is(err, ErrBusy) {
			t.Errorf("%s %s during a drill = %v, want ErrBusy", c.op, c.trigger, err)
		}
		drill()
		other, err := e.m.begin(c.op, c.trigger)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.m.begin(OpDrill, ""); !errors.Is(err, ErrBusy) {
			t.Errorf("a drill during %s %s = %v, want ErrBusy", c.op, c.trigger, err)
		}
		other()
	}
}

func TestDrillRefusesOtherSnapshots(t *testing.T) {
	e := newEnv(t)
	dump := e.host.addRecord(testNow, "/blog-db.dump", "app:blog", "kind:dump", "target:db")
	other := e.host.addRecord(testNow, "/", "app:shop", "kind:volume", "target:uploads")
	vol := e.host.addRecord(testNow, "/", "app:blog", "kind:volume", "target:uploads")
	drill, err := e.m.BeginDrill(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer drill.Close()
	dir := t.TempDir()
	for _, id := range []string{dump.ShortID, other.ShortID, "latest", "--help"} {
		if _, err := drill.RestoreVolume(context.Background(), blog, id, dir); !errors.Is(err, ErrSnapshotNotFound) {
			t.Errorf("RestoreVolume(%s) = %v, want ErrSnapshotNotFound", id, err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "x"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := drill.RestoreVolume(context.Background(), blog, vol.ShortID, dir); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Errorf("a directory that is not empty = %v", err)
	}
	if _, err := drill.RestoreVolume(context.Background(), blog, vol.ShortID, "relative"); err == nil {
		t.Error("a relative directory must be refused")
	}
	if calls := e.host.calls("restic restore"); len(calls) != 0 {
		t.Errorf("restore ran: %q", calls)
	}
}

func TestDrillUsesReadOnlyKeyWithoutLocks(t *testing.T) {
	e := newEnv(t, func(o *Options) {
		o.Repository.DrillAccessKeyID = testDrillKey
		o.Repository.DrillSecretAccessKey = testDrillSecret
	})
	dump := e.host.addRecord(testNow, "/blog-db.dump", "app:blog", "kind:dump", "target:db")
	var got []runnerCall
	e.host.set("restic --no-lock", func(_ context.Context, cmd runner.Cmd) (string, error) {
		got = append(got, runnerCall{args: cmd.Args, env: cmd.Env})
		return "the dump\n", nil
	})
	drill, err := e.m.BeginDrill(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer drill.Close()
	if !drill.ReadOnly() {
		t.Error("ReadOnly = false with a drill key")
	}
	var out bytes.Buffer
	if err := drill.ReadDump(context.Background(), blog, dump.ShortID, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "the dump\n" {
		t.Errorf("dump = %q", out.String())
	}
	if len(got) != 1 {
		t.Fatalf("drill calls = %+v", got)
	}
	wantArgs := []string{"--no-lock", "dump", dump.ID, "/blog-db.dump"}
	if !slices.Equal(got[0].args, wantArgs) {
		t.Errorf("args = %q, want %q", got[0].args, wantArgs)
	}
	if !slices.Contains(got[0].env, "AWS_ACCESS_KEY_ID="+testDrillKey) ||
		!slices.Contains(got[0].env, "AWS_SECRET_ACCESS_KEY="+testDrillSecret) ||
		slices.Contains(got[0].env, "AWS_ACCESS_KEY_ID="+testAccessKey) {
		t.Errorf("env = %q", got[0].env)
	}
	// Listing and opening the repository keep the regular key.
	for _, c := range e.host.run.Calls() {
		if commandKey(c) != "restic --no-lock" && !slices.Contains(c.Env, "AWS_ACCESS_KEY_ID="+testAccessKey) && c.Name == "restic" {
			t.Errorf("%s ran without the regular key", c)
		}
	}
}

// A drill downloads all it restores over the line the apps serve on: its
// restic commands, and only they, are held to the download limit.
func TestDrillLimitsItsDownloads(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.Repository.DrillDownloadKiB = 6103 })
	dump := e.host.addRecord(testNow, "/blog-db.dump", "app:blog", "kind:dump", "target:db")
	vol := e.host.addRecord(testNow, "/", "app:blog", "kind:volume", "target:uploads")
	var got [][]string
	e.host.set("restic --limit-download", func(_ context.Context, cmd runner.Cmd) (string, error) {
		got = append(got, cmd.Args)
		return "the dump\n", nil
	})
	drill, err := e.m.BeginDrill(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer drill.Close()
	if err := drill.ReadDump(context.Background(), blog, dump.ShortID, io.Discard); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "uploads")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := drill.RestoreVolume(context.Background(), blog, vol.ShortID, dir); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("limited calls = %q, want the dump and the restore", got)
	}
	for i, sub := range []string{"dump", "restore"} {
		if len(got[i]) < 3 || !slices.Equal(got[i][:2], []string{"--limit-download", "6103"}) || !slices.Contains(got[i], sub) {
			t.Errorf("args = %q, want --limit-download 6103 … %s", got[i], sub)
		}
	}
	for _, c := range e.host.run.Calls() {
		if c.Name == "restic" && commandKey(c) != "restic --limit-download" && slices.Contains(c.Args, "--limit-download") {
			t.Errorf("%s is limited outside a drill", c)
		}
	}
}

func TestDrillMasksTheDrillKey(t *testing.T) {
	e := newEnv(t, func(o *Options) {
		o.Repository.DrillAccessKeyID = testDrillKey
		o.Repository.DrillSecretAccessKey = testDrillSecret
	})
	vol := e.host.addRecord(testNow, "/", "app:blog", "kind:volume", "target:uploads")
	e.host.set("restic --no-lock", func(_ context.Context, cmd runner.Cmd) (string, error) {
		_, _ = cmd.Stderr.Write([]byte("Fatal: access denied for " + testDrillKey + "\n"))
		return "", exit("restic", 1)
	})
	drill, err := e.m.BeginDrill(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer drill.Close()
	_, err = drill.RestoreVolume(context.Background(), blog, vol.ShortID, t.TempDir())
	if err == nil {
		t.Fatal("the restore must fail")
	}
	if strings.Contains(err.Error(), testDrillKey) {
		t.Errorf("error shows the drill key: %v", err)
	}
}

func TestBeginDrillWithoutRepository(t *testing.T) {
	e := newEnv(t)
	e.host.set("restic cat", func(context.Context, runner.Cmd) (string, error) { return "", exit("restic", 10) })
	if _, err := e.m.BeginDrill(context.Background()); !errors.Is(err, ErrNoRepository) {
		t.Errorf("BeginDrill = %v, want ErrNoRepository", err)
	}
	if e.m.State().Busy {
		t.Error("a failed BeginDrill holds the repository")
	}
	if calls := e.host.calls("restic init"); len(calls) != 0 {
		t.Errorf("a drill initialized the repository: %q", calls)
	}
}

type runnerCall struct {
	args []string
	env  []string
}
