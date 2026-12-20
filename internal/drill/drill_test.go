package drill

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tricknotes/koroku/internal/backup"
	"github.com/tricknotes/koroku/internal/clock"
	"github.com/tricknotes/koroku/internal/compose"
	"github.com/tricknotes/koroku/internal/health"
	"github.com/tricknotes/koroku/internal/runner"
	"github.com/tricknotes/koroku/internal/secrets"
	"github.com/tricknotes/koroku/internal/store"
)

var testNow = time.Date(2026, 12, 20, 19, 0, 0, 0, time.UTC) // 04:00 JST

const secretValue = "pg-password-123456"

// fakeRepo is the backup repository.
type fakeRepo struct {
	mu        sync.Mutex
	busy      bool
	held      bool
	snaps     []backup.Snapshot
	beginErr  error
	snapErr   error
	dump      string
	dumpErr   error
	restoreFn func(dir string) error
	restored  []string
	read      []string
}

func (r *fakeRepo) BeginDrill(context.Context) (Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.busy || r.held {
		return nil, backup.ErrBusy
	}
	if r.beginErr != nil {
		return nil, r.beginErr
	}
	r.held = true
	return &fakeSession{r: r}, nil
}

type fakeSession struct {
	r      *fakeRepo
	closed bool
}

func (s *fakeSession) Snapshots(context.Context, store.App) ([]backup.Snapshot, error) {
	return slices.Clone(s.r.snaps), s.r.snapErr
}

func (s *fakeSession) RestoreVolume(_ context.Context, _ store.App, id, dir string) (backup.VolumeCheck, error) {
	s.r.mu.Lock()
	s.r.restored = append(s.r.restored, id)
	fn := s.r.restoreFn
	s.r.mu.Unlock()
	if fn != nil {
		if err := fn(dir); err != nil {
			return backup.VolumeCheck{}, err
		}
	}
	return backup.VolumeCheck{Files: 2, Bytes: 10}, nil
}

func (s *fakeSession) ReadDump(ctx context.Context, _ store.App, id string, w io.Writer) error {
	s.r.mu.Lock()
	s.r.read = append(s.r.read, id)
	dump, err := s.r.dump, s.r.dumpErr
	s.r.mu.Unlock()
	if _, werr := io.WriteString(w, dump); werr != nil {
		return werr
	}
	return err
}

func (s *fakeSession) Close() {
	if s.closed {
		return
	}
	s.closed = true
	s.r.mu.Lock()
	s.r.held = false
	s.r.mu.Unlock()
}

// fakeReleases answers with a fixed configuration.
type fakeReleases struct {
	config string
	dir    string
	err    error
}

func (f fakeReleases) ReleaseConfig(context.Context, store.App) (compose.Project, string, error) {
	if f.err != nil {
		return compose.Project{}, "", f.err
	}
	p, err := compose.ParseProject([]byte(f.config))
	return p, f.dir, err
}

func (f fakeReleases) OutputMasker(context.Context, store.App) (*secrets.Masker, error) {
	return secrets.NewMasker(secretValue), nil
}

type env struct {
	t       *testing.T
	s       *Service
	st      *store.Store
	repo    *fakeRepo
	run     *runner.Fake
	app     store.App
	dir     string
	loaded  *strings.Builder
	loadErr error
	mu      sync.Mutex
}

func newEnv(t *testing.T, mutate ...func(*Options, *env)) *env {
	t.Helper()
	st, err := store.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	app, err := st.CreateApp(context.Background(), store.App{
		Slug: "blog", RepoFullName: "octo/blog", DefaultBranch: "main", WebService: "web", WebPort: 3000,
		HealthcheckPath: "/", DesiredState: store.DesiredRunning, Environment: store.EnvironmentProduction,
	}, 20000, 20999, testNow)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, st: st, repo: &fakeRepo{dump: "the dump\n"}, run: &runner.Fake{}, app: app, dir: t.TempDir(), loaded: &strings.Builder{}}
	e.run.Handler = e.handle
	release := filepath.Join(e.dir, "release")
	if err := os.Mkdir(release, 0o755); err != nil {
		t.Fatal(err)
	}
	opts := Options{
		Store:      st,
		Repository: e.repo,
		Releases: fakeReleases{dir: release, config: `{"name":"koroku-blog","services":{
			"db":{"image":"postgres:17","environment":{"POSTGRES_PASSWORD":"` + secretValue + `"},
				"healthcheck":{"test":["CMD","pg_isready"]},
				"volumes":[{"type":"volume","source":"pgdata","target":"/var/lib/postgresql/data"}]},
			"web":{"image":"koroku-blog-web:42","ports":[{"target":3000}]}}}`},
		Runner:      e.run,
		Clock:       clock.NewFake(testNow),
		AppsDir:     filepath.Join(e.dir, "apps"),
		WorkDir:     filepath.Join(e.dir, "restore-drills"),
		Limits:      compose.DrillLimits{CPUs: 1, MemoryBytes: 1 << 30},
		VolumeNames: func(context.Context, store.App) ([]string, error) { return []string{"pgdata", "uploads"}, nil },
		Disk: func(string) (DiskSpace, error) {
			return DiskSpace{Available: 100 << 30, Used: 10 << 30, Usable: 110 << 30}, nil
		},
		MemAvailable: func() (uint64, error) { return 4 << 30, nil },
		Settle:       time.Millisecond,
		Location:     time.FixedZone("JST", 9*3600),
		Hour:         4,
	}
	for _, fn := range mutate {
		fn(&opts, e)
	}
	s, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	e.s = s
	return e
}

func (e *env) handle(ctx context.Context, cmd runner.Cmd) (string, error) {
	args := strings.Join(cmd.Args, " ")
	switch {
	case strings.Contains(args, " up -d --wait"):
		return "", nil
	case strings.Contains(args, " ps -q -- db"):
		return "c0ffee\n", nil
	case strings.HasPrefix(args, "exec -i c0ffee sh -c"):
		data, err := readStdin(ctx, cmd.Stdin)
		if err != nil {
			return "", err
		}
		e.mu.Lock()
		e.loaded.Write(data)
		err = e.loadErr
		e.mu.Unlock()
		if err != nil {
			_, _ = io.WriteString(cmd.Stderr, "pg_restore: connection to postgres://u:"+secretValue+"@db failed\n")
		}
		return "", err
	case strings.Contains(args, " down --volumes"), strings.HasPrefix(args, "volume "), strings.HasPrefix(args, "compose ls"):
		return "", nil
	}
	e.t.Errorf("unexpected command: %s", cmd)
	return "", errors.New("unexpected")
}

func (e *env) snapshot(id string, kind backup.Kind, target string, age time.Duration) {
	e.repo.snaps = append(e.repo.snaps, backup.Snapshot{ID: id, Time: testNow.Add(-age), Kind: kind, Target: target, Size: 1000})
}

func (e *env) setHooks(dump, load bool) {
	e.t.Helper()
	app := e.app
	if dump {
		app.DumpHookService, app.DumpHookCommand = "db", "pg_dump -Fc app"
	}
	if load {
		app.LoadHookService, app.LoadHookCommand = "db", "pg_restore -d app"
	}
	deployID := int64(1)
	app.CurrentDeploymentID = &deployID
	e.app = app
}

// runManual starts a manual drill and waits for its end.
func (e *env) runManual(snapshotID string) store.RestoreDrill {
	e.t.Helper()
	d, err := e.s.Start(context.Background(), e.app, snapshotID)
	if err != nil {
		e.t.Fatalf("Start: %v", err)
	}
	for range 500 {
		got, err := e.st.GetRestoreDrill(context.Background(), d.ID)
		if err != nil {
			e.t.Fatal(err)
		}
		if got.Status != store.DrillRunning {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	e.t.Fatal("the drill did not finish")
	return store.RestoreDrill{}
}

func (e *env) commands() []string {
	var out []string
	for _, c := range e.run.Calls() {
		out = append(out, strings.Join(c.Args, " "))
	}
	return out
}

func TestDrillRestoresEveryTargetInIsolation(t *testing.T) {
	e := newEnv(t)
	e.setHooks(true, true)
	e.snapshot("aaaa0001", backup.KindVolume, "uploads", 30*time.Hour)
	e.snapshot("aaaa0002", backup.KindDump, "db", 2*time.Hour)
	e.snapshot("aaaa0003", backup.KindVolume, "uploads", 40*time.Hour) // older
	e.snapshot("aaaa0004", backup.KindDump, "worker", time.Hour)       // another service
	e.app.BackupExcludeVolumes = []string{"pgdata"}

	d := e.runManual("")
	if d.Status != store.DrillSucceeded || d.Error != "" {
		t.Fatalf("drill = %+v", d)
	}
	if len(d.Targets) != 2 {
		t.Fatalf("targets = %+v", d.Targets)
	}
	vol, dump := d.Targets[0], d.Targets[1]
	if vol.Kind != "volume" || vol.Target != "uploads" || vol.SnapshotID != "aaaa0001" || vol.Check != store.DrillCheckRestored ||
		vol.Files != 2 || vol.Bytes != 10 {
		t.Errorf("volume target = %+v", vol)
	}
	if dump.Kind != "dump" || dump.Target != "db" || dump.SnapshotID != "aaaa0002" || dump.Check != store.DrillCheckLoaded ||
		dump.Bytes != int64(len("the dump\n")) {
		t.Errorf("dump target = %+v", dump)
	}
	if e.loaded.String() != "the dump\n" {
		t.Errorf("the load hook read %q", e.loaded.String())
	}
	cmds := e.commands()
	project := ProjectName(e.app.Slug, d.ID)
	for _, c := range cmds {
		if strings.Contains(c, "koroku-blog") {
			t.Errorf("a command touched the app's project: %s", c)
		}
	}
	if !slices.ContainsFunc(cmds, func(c string) bool {
		return strings.HasPrefix(c, "compose -p "+project+" -f ") && strings.HasSuffix(c, "up -d --wait --wait-timeout 300 --pull never")
	}) {
		t.Errorf("no isolated up in %q", cmds)
	}
	if !slices.ContainsFunc(cmds, func(c string) bool {
		return strings.Contains(c, project) && strings.Contains(c, "down --volumes --remove-orphans")
	}) {
		t.Errorf("the isolated project was not removed: %q", cmds)
	}
	if !slices.Contains(cmds, "exec -i c0ffee sh -c pg_restore -d app") {
		t.Errorf("no load in %q", cmds)
	}
	if e.repo.held {
		t.Error("the repository is still held")
	}
	if entries, _ := os.ReadDir(filepath.Join(e.dir, "restore-drills")); len(entries) != 0 {
		t.Errorf("scratch left behind: %v", entries)
	}
	log, err := os.ReadFile(e.s.LogPath("blog", d.ID))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(log), secretValue) {
		t.Errorf("the log shows a secret:\n%s", log)
	}
	if !strings.Contains(string(log), "==> ") {
		t.Errorf("the log has no headlines:\n%s", log)
	}
}

func TestDrillFailuresAndWarnings(t *testing.T) {
	e := newEnv(t)
	e.setHooks(true, true)
	e.loadErr = &runner.ExitError{Cmd: "docker", Code: 1}
	e.snapshot("aaaa0001", backup.KindVolume, "uploads", 72*time.Hour) // stale
	e.snapshot("aaaa0002", backup.KindDump, "db", time.Hour)
	// pgdata has no snapshot at all.

	d := e.runManual("")
	if d.Status != store.DrillFailed {
		t.Fatalf("drill = %+v", d)
	}
	byTarget := map[string]store.DrillTarget{}
	for _, tg := range d.Targets {
		byTarget[tg.Target] = tg
	}
	if got := byTarget["pgdata"]; got.Status != store.DrillFailed || got.Reason != store.DrillReasonNoSnapshot {
		t.Errorf("pgdata = %+v", got)
	}
	if got := byTarget["uploads"]; got.Status != store.DrillWarning || got.Reason != store.DrillReasonStale || got.Check != store.DrillCheckRestored {
		t.Errorf("uploads = %+v", got)
	}
	dump := byTarget["db"]
	if dump.Status != store.DrillFailed || dump.Reason != store.DrillReasonError || !strings.Contains(dump.Message, "load hook failed") {
		t.Errorf("db = %+v", dump)
	}
	if strings.Contains(dump.Message, secretValue) {
		t.Errorf("message shows a secret: %s", dump.Message)
	}
	// The isolated project is removed after a failure too.
	if !slices.ContainsFunc(e.commands(), func(c string) bool { return strings.Contains(c, "down --volumes") }) {
		t.Error("the isolated project was not removed after the failure")
	}
}

func TestDrillReadsDumpWhenItCannotLoad(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Options, *env)
		load   bool
		reason string
		status string
	}{
		{"no load hook", nil, false, store.DrillReasonNoLoadHook, store.DrillSucceeded},
		{"no release", func(o *Options, _ *env) { o.Releases = fakeReleases{err: errors.New("gone")} }, true, store.DrillReasonNotDeployed, store.DrillSucceeded},
		{"low memory", func(o *Options, _ *env) { o.MemAvailable = func() (uint64, error) { return 100 << 20, nil } }, true, store.DrillReasonMemory, store.DrillWarning},
		{"secrets", func(o *Options, e *env) {
			o.Releases = fakeReleases{dir: e.dir, config: `{"services":{"db":{"image":"postgres:17","secrets":[{"source":"pw"}]}}}`}
		}, true, store.DrillReasonUnsupported, store.DrillWarning},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var mutate []func(*Options, *env)
			if c.mutate != nil {
				mutate = append(mutate, c.mutate)
			}
			e := newEnv(t, append(mutate, func(o *Options, _ *env) {
				o.VolumeNames = func(context.Context, store.App) ([]string, error) { return nil, nil }
			})...)
			e.setHooks(true, c.load)
			e.snapshot("aaaa0002", backup.KindDump, "db", time.Hour)
			d := e.runManual("")
			if len(d.Targets) != 1 {
				t.Fatalf("drill = %+v", d)
			}
			got := d.Targets[0]
			if got.Check != store.DrillCheckRead || got.Reason != c.reason || got.Status != c.status || got.Bytes != int64(len("the dump\n")) {
				t.Errorf("target = %+v", got)
			}
			if slices.ContainsFunc(e.commands(), func(c string) bool { return strings.Contains(c, " up ") }) {
				t.Errorf("a project was started: %q", e.commands())
			}
		})
	}
}

func TestDrillEmptyDumpFails(t *testing.T) {
	e := newEnv(t, func(o *Options, _ *env) {
		o.VolumeNames = func(context.Context, store.App) ([]string, error) { return nil, nil }
	})
	e.setHooks(true, true)
	e.repo.dump = ""
	e.snapshot("aaaa0002", backup.KindDump, "db", time.Hour)
	d := e.runManual("")
	if d.Status != store.DrillFailed || !strings.Contains(d.Targets[0].Message, "empty") {
		t.Errorf("drill = %+v", d)
	}
	if e.loaded.Len() != 0 {
		t.Errorf("the load hook read %q", e.loaded.String())
	}
}

func TestDrillSkipsVolumeWithoutDiskSpace(t *testing.T) {
	e := newEnv(t, func(o *Options, _ *env) {
		o.Disk = func(string) (DiskSpace, error) {
			return DiskSpace{Available: 2 << 30, Used: 80 << 30, Usable: 82 << 30}, nil
		}
	})
	e.app.BackupExcludeVolumes = []string{"pgdata"}
	e.snapshot("aaaa0001", backup.KindVolume, "uploads", time.Hour)
	d := e.runManual("")
	got := d.Targets[0]
	if got.Status != store.DrillWarning || got.Reason != store.DrillReasonDisk || got.Check != "" {
		t.Errorf("target = %+v", got)
	}
	if len(e.repo.restored) != 0 {
		t.Errorf("restored %v", e.repo.restored)
	}
}

// A dump is not loaded when the disk has no room for it, and a load that
// fills the disk is stopped: either way the dump is still read.
func TestDrillDoesNotFillTheDiskWithALoadedDump(t *testing.T) {
	roomy := DiskSpace{Available: 100 << 30, Used: 10 << 30, Usable: 110 << 30}
	full := DiskSpace{Available: 2 << 30, Used: 108 << 30, Usable: 110 << 30}
	check := func(t *testing.T, e *env) store.DrillTarget {
		t.Helper()
		d := e.runManual("")
		got := d.Targets[0]
		if got.Status != store.DrillWarning || got.Reason != store.DrillReasonDisk || got.Check != store.DrillCheckRead || got.Bytes != int64(len(e.repo.dump)) {
			t.Errorf("target = %+v", got)
		}
		return got
	}
	t.Run("before the load", func(t *testing.T) {
		e := newEnv(t, func(o *Options, _ *env) {
			o.VolumeNames = nil
			o.Disk = func(string) (DiskSpace, error) { return full, nil }
		})
		e.setHooks(true, true)
		e.snapshot("dddd0001", backup.KindDump, "db", time.Hour)
		check(t, e)
		if cmds := e.commands(); len(cmds) != 0 {
			t.Errorf("commands = %v, want none: nothing is started", cmds)
		}
	})
	t.Run("during the load", func(t *testing.T) {
		var filling atomic.Bool
		e := newEnv(t, func(o *Options, e *env) {
			o.VolumeNames = nil
			o.DiskPoll = time.Millisecond
			o.Disk = func(string) (DiskSpace, error) {
				if filling.Load() {
					return full, nil
				}
				return roomy, nil
			}
			e.run.Handler = func(ctx context.Context, cmd runner.Cmd) (string, error) {
				if len(cmd.Args) > 0 && cmd.Args[0] == "exec" {
					// The hook writes and writes, until it is stopped.
					filling.Store(true)
					<-ctx.Done()
					return "", ctx.Err()
				}
				return e.handle(ctx, cmd)
			}
		})
		e.setHooks(true, true)
		e.snapshot("dddd0001", backup.KindDump, "db", time.Hour)
		check(t, e)
		cmds := e.commands()
		if !slices.ContainsFunc(cmds, func(c string) bool { return strings.Contains(c, " down --volumes") }) {
			t.Errorf("commands = %v, want the drill project removed", cmds)
		}
		if len(e.repo.read) != 2 {
			t.Errorf("read %v, want the dump read again after the load was stopped", e.repo.read)
		}
	})
}

func TestDrillOneSnapshot(t *testing.T) {
	e := newEnv(t)
	e.snapshot("aaaa0001", backup.KindVolume, "uploads", time.Hour)
	e.snapshot("bbbb0001", backup.KindVolume, "pgdata", time.Hour)
	d := e.runManual("bbbb0001")
	if len(d.Targets) != 1 || d.Targets[0].Target != "pgdata" || d.Scope != store.DrillScopeSnapshot {
		t.Errorf("drill = %+v", d)
	}
	// A snapshot that was picked is not judged by its age: that it is old
	// says nothing about the newest backup.
	e.snapshot("dddd0001", backup.KindVolume, "pgdata", 72*time.Hour)
	if d := e.runManual("dddd0001"); d.Status != store.DrillSucceeded || d.Targets[0].Reason != "" {
		t.Errorf("picked old snapshot = %s %+v", d.Status, d.Targets)
	}
	if _, err := e.s.Start(context.Background(), e.app, "cccc0001"); !errors.Is(err, ErrSnapshotNotFound) {
		t.Errorf("unknown snapshot = %v", err)
	}
	if e.repo.held {
		t.Error("a refused drill holds the repository")
	}
}

func TestDrillRefusals(t *testing.T) {
	e := newEnv(t, func(o *Options, _ *env) {
		o.VolumeNames = func(context.Context, store.App) ([]string, error) { return nil, nil }
	})
	if _, err := e.s.Start(context.Background(), e.app, ""); !errors.Is(err, ErrNothingToDrill) {
		t.Errorf("nothing to drill = %v", err)
	}
	e.repo.busy = true
	if _, err := e.s.Start(context.Background(), e.app, ""); !errors.Is(err, ErrBusy) {
		t.Errorf("busy = %v", err)
	}
	off := newEnv(t, func(o *Options, _ *env) { o.Repository = nil })
	if _, err := off.s.Start(context.Background(), off.app, ""); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("not configured = %v", err)
	}
}

func TestScheduledDrillSkipsAppWithoutSnapshots(t *testing.T) {
	e := newEnv(t)
	_, ok, err := e.s.RunScheduled(context.Background(), e.app)
	if err != nil || ok {
		t.Errorf("RunScheduled = %v, %v; want no drill", ok, err)
	}
	e.snapshot("aaaa0001", backup.KindVolume, "uploads", time.Hour)
	d, ok, err := e.s.RunScheduled(context.Background(), e.app)
	if err != nil || !ok || d.Trigger != store.DrillTriggerScheduled || d.Status != store.DrillFailed {
		// pgdata has no snapshot: the drill runs and fails on it.
		t.Errorf("RunScheduled = %+v, %v, %v", d, ok, err)
	}
}

// A repository that cannot be opened or listed is a failed drill on record,
// by hand and on the schedule: that is what a drill is there to find.
func TestDrillThatCannotOpenTheRepositoryIsRecorded(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(*fakeRepo)
		want string
	}{
		{"open", func(r *fakeRepo) { r.beginErr = errors.New("wrong password " + secretValue) }, "open the backup repository: wrong password [MASKED]"},
		{"list", func(r *fakeRepo) { r.snapErr = errors.New("no such key") }, "list the snapshots of blog: no such key"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.snapshot("aaaa0001", backup.KindVolume, "uploads", time.Hour)
			c.set(e.repo)
			d, ok, err := e.s.RunScheduled(context.Background(), e.app)
			if err != nil || !ok || d.Status != store.DrillFailed || !strings.Contains(d.Error, c.want) || len(d.Targets) != 0 {
				t.Errorf("RunScheduled = %+v, %v, %v; want a failed drill with %q", d, ok, err, c.want)
			}
			if d := e.runManual(""); d.Status != store.DrillFailed || !strings.Contains(d.Error, c.want) {
				t.Errorf("manual = %+v; want a failed drill with %q", d, c.want)
			}
			if e.repo.held {
				t.Error("a drill that failed before its targets holds the repository")
			}
			log, err := os.ReadFile(e.s.LogPath("blog", d.ID))
			if err != nil || !strings.Contains(string(log), c.want) || strings.Contains(string(log), secretValue) {
				t.Errorf("log = %q, %v", log, err)
			}
		})
	}
}

// Before the first backup there is no repository: nothing is recorded.
func TestDrillWithoutRepository(t *testing.T) {
	e := newEnv(t)
	e.repo.beginErr = fmt.Errorf("check the repository: %w", backup.ErrNoRepository)
	if _, err := e.s.Start(context.Background(), e.app, ""); !errors.Is(err, ErrNoBackups) {
		t.Errorf("Start = %v, want ErrNoBackups", err)
	}
	if _, ok, err := e.s.RunScheduled(context.Background(), e.app); ok || err != nil {
		t.Errorf("RunScheduled = %v, %v; want no drill", ok, err)
	}
	if drills, err := e.st.ListRestoreDrills(context.Background(), e.app.ID, 10); err != nil || len(drills) != 0 {
		t.Errorf("recorded drills = %+v, %v", drills, err)
	}
}

// The schedule loop is watched for liveness (ARCHITECTURE 10.11), so it has
// to come round on a host without backups too.
func TestRunBeatsWithoutBackups(t *testing.T) {
	clk := clock.NewFake(testNow)
	monitor := &health.Monitor{Clock: clk}
	e := newEnv(t, func(o *Options, _ *env) {
		o.Repository = nil
		o.Clock = clk
		o.PollInterval = time.Millisecond
		o.Heartbeat = monitor.Loop("restore-drill", 30*time.Second)
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = e.s.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	clk.Advance(time.Hour)
	for range 500 {
		if len(monitor.Stalled()) == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Errorf("stalled loops = %v", monitor.Stalled())
}

func TestDueAndOverdue(t *testing.T) {
	e := newEnv(t)
	app := store.App{RestoreDrillDays: 7}
	week := testNow.Add(-7 * 24 * time.Hour)
	// Started late, behind other drills or a busy repository: the next one
	// is still due at the check a week later.
	late := testNow.Add(-7*24*time.Hour + 3*time.Hour + 59*time.Minute)
	// Started by hand in the afternoon: due at the seventh check after it.
	afternoon := testNow.Add(-7*24*time.Hour + 11*time.Hour)
	nextAfternoon := afternoon.Add(24 * time.Hour)
	recent := testNow.Add(-6 * 24 * time.Hour)
	for _, c := range []struct {
		name string
		last *time.Time
		want bool
	}{{"never", nil, true}, {"a week ago", &week, true}, {"late", &late, true}, {"afternoon", &afternoon, true}, {"the afternoon after", &nextAfternoon, false}, {"6 days ago", &recent, false}} {
		if got := e.s.Due(app, c.last, testNow); got != c.want {
			t.Errorf("Due(%s) = %v, want %v", c.name, got, c.want)
		}
	}
	daily := store.App{RestoreDrillDays: 1}
	yesterdayLate := testNow.Add(-24*time.Hour + 90*time.Minute)
	if !e.s.Due(daily, &yesterdayLate, testNow) {
		t.Error("a daily drill that started 90 minutes late is not due the next day")
	}
	if e.s.Due(daily, &yesterdayLate, testNow.Add(-time.Minute)) {
		t.Error("a daily drill is due before the next check")
	}
	if e.s.Due(store.App{RestoreDrillDays: 0}, nil, testNow) {
		t.Error("drills that are off are never due")
	}
	old := testNow.Add(-15 * 24 * time.Hour)
	if !Overdue(app, &old, testNow) || Overdue(app, &week, testNow) || Overdue(app, nil, testNow) {
		t.Error("Overdue")
	}
}

func TestNextDrill(t *testing.T) {
	e := newEnv(t)
	app := store.App{RestoreDrillDays: 7}
	// Never drilled: the next daily check, tomorrow 04:00 JST (it is 04:00 now).
	got := e.s.NextDrill(app, nil, testNow)
	if want := testNow.Add(24 * time.Hour); got == nil || !got.Equal(want) {
		t.Errorf("NextDrill(never) = %v, want %v", got, want)
	}
	last := testNow.Add(-2 * 24 * time.Hour)
	got = e.s.NextDrill(app, &last, testNow)
	if want := testNow.Add(5 * 24 * time.Hour); got == nil || !got.Equal(want) {
		t.Errorf("NextDrill(2 days ago) = %v, want %v", got, want)
	}
	// A drill that started late does not move the next one.
	late := testNow.Add(-2*24*time.Hour + 90*time.Minute)
	got = e.s.NextDrill(app, &late, testNow)
	if want := testNow.Add(5 * 24 * time.Hour); got == nil || !got.Equal(want) {
		t.Errorf("NextDrill(2 days ago, late) = %v, want %v", got, want)
	}
	if e.s.NextDrill(store.App{}, nil, testNow) != nil {
		t.Error("drills that are off have no next drill")
	}
}

func TestStaleAfter(t *testing.T) {
	running := store.App{DesiredState: store.DesiredRunning, DumpIntervalHours: 6}
	sleeping := running
	since := testNow
	sleeping.SleepingSince = &since
	stopped := store.App{DesiredState: store.DesiredStopped, DumpIntervalHours: 6}
	for _, c := range []struct {
		app  store.App
		kind backup.Kind
		want time.Duration
	}{
		{running, backup.KindVolume, 48 * time.Hour},
		{running, backup.KindDump, 12 * time.Hour},
		{sleeping, backup.KindDump, 48 * time.Hour},
		{stopped, backup.KindDump, 0},
	} {
		if got := staleAfter(c.app, c.kind); got != c.want {
			t.Errorf("staleAfter(%+v, %s) = %v, want %v", c.app, c.kind, got, c.want)
		}
	}
}

// TestRecoverDoesNotWaitForDocker starts koroku's recovery while Docker does
// not answer: the interrupted drill is settled at once, the call returns,
// and no drill starts until what is left on the host has been removed.
func TestRecoverDoesNotWaitForDocker(t *testing.T) {
	e := newEnv(t)
	e.snapshot("aaaa0001", backup.KindVolume, "uploads", time.Hour)
	interrupted, err := e.st.StartRestoreDrill(context.Background(), e.app.ID, store.DrillTriggerScheduled, store.DrillScopeAll, testNow)
	if err != nil {
		t.Fatal(err)
	}
	answer := make(chan struct{})
	e.run.Handler = func(ctx context.Context, cmd runner.Cmd) (string, error) {
		<-answer
		return e.handle(ctx, cmd)
	}

	returned := make(chan (<-chan struct{}), 1)
	go func() { returned <- e.s.Recover(context.Background()) }()
	var removed <-chan struct{}
	select {
	case removed = <-returned:
	case <-time.After(5 * time.Second):
		close(answer)
		t.Fatal("Recover waits for Docker")
	}
	if got, _ := e.st.GetRestoreDrill(context.Background(), interrupted.ID); got.Status != store.DrillFailed {
		t.Errorf("the interrupted drill = %+v, want failed before Recover returns", got)
	}
	select {
	case <-removed:
		t.Error("the removal is reported as done before Docker answered")
	default:
	}
	if _, err := e.s.Start(context.Background(), e.app, ""); !errors.Is(err, ErrBusy) {
		t.Errorf("Start during the removal = %v, want ErrBusy", err)
	}

	close(answer)
	select {
	case <-removed:
	case <-time.After(5 * time.Second):
		t.Fatal("the removal did not finish")
	}
	// Start no longer answers ErrBusy (runManual fails the test on an error).
	e.runManual("")
}

func TestRecoverRemovesLeftovers(t *testing.T) {
	e := newEnv(t)
	d, err := e.st.StartRestoreDrill(context.Background(), e.app.ID, store.DrillTriggerScheduled, store.DrillScopeAll, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(e.dir, "restore-drills", "7", "volume-x"), 0o700); err != nil {
		t.Fatal(err)
	}
	e.run.Handler = func(_ context.Context, cmd runner.Cmd) (string, error) {
		switch {
		case strings.Join(cmd.Args, " ") == "compose ls --all --format json":
			return `[{"Name":"korokudrill-blog-7","Status":"exited(1)"},{"Name":"korokudrill-other-9","Status":"running(1)"},{"Name":"koroku-blog","Status":"running(2)"}]`, nil
		case len(cmd.Args) > 1 && cmd.Args[0] == "volume" && cmd.Args[1] == "ls":
			return "korokudrill-blog-7_drill_0\tblog-7\nkorokudrill-other-9_drill_0\tother-9\n", nil
		}
		return "", nil
	}
	<-e.s.Recover(context.Background())
	got, _ := e.st.GetRestoreDrill(context.Background(), d.ID)
	if got.Status != store.DrillFailed {
		t.Errorf("interrupted drill = %+v", got)
	}
	cmds := e.commands()
	for _, want := range []string{
		fmt.Sprintf("compose -p %s down --volumes --remove-orphans --timeout 10", ProjectName(e.app.Slug, d.ID)),
		"compose -p korokudrill-blog-7 down --volumes --remove-orphans --timeout 10",
		"volume rm -- korokudrill-blog-7_drill_0",
	} {
		if !slices.Contains(cmds, want) {
			t.Errorf("missing %q in %q", want, cmds)
		}
	}
	for _, c := range cmds {
		if strings.Contains(c, "koroku-blog") {
			t.Errorf("an app project was touched: %s", c)
		}
		// Another koroku on the same Docker host owns the app "other".
		if strings.Contains(c, "other-9") {
			t.Errorf("a drill of another koroku was touched: %s", c)
		}
	}
	if entries, _ := os.ReadDir(filepath.Join(e.dir, "restore-drills")); len(entries) != 0 {
		t.Errorf("scratch left behind: %v", entries)
	}
}

// readStdin reads r to its end unless ctx ends first, which is what killing
// the process looks like to the caller.
func readStdin(ctx context.Context, r io.Reader) ([]byte, error) {
	type result struct {
		data []byte
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		data, err := io.ReadAll(r)
		ch <- result{data, err}
	}()
	select {
	case res := <-ch:
		return res.data, res.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestParseName(t *testing.T) {
	for name, want := range map[string]struct {
		slug string
		id   int64
		ok   bool
	}{
		"blog-7":       {"blog", 7, true},
		"my-blog-12":   {"my-blog", 12, true},
		"blog":         {"", 0, false},
		"-7":           {"", 0, false},
		"blog-0":       {"", 0, false},
		"blog-07":      {"", 0, false},
		"blog-x":       {"", 0, false},
		"blog-7-extra": {"", 0, false},
	} {
		slug, id, ok := parseName(name)
		if slug != want.slug || id != want.id || ok != want.ok {
			t.Errorf("parseName(%q) = %q, %d, %v", name, slug, id, ok)
		}
	}
}
