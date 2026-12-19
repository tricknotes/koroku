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
	"testing"
	"time"

	"github.com/tricknotes/koroku/internal/backup"
	"github.com/tricknotes/koroku/internal/clock"
	"github.com/tricknotes/koroku/internal/compose"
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
	r.held = true
	return &fakeSession{r: r}, nil
}

type fakeSession struct {
	r      *fakeRepo
	closed bool
}

func (s *fakeSession) Snapshots(context.Context, store.App) ([]backup.Snapshot, error) {
	return slices.Clone(s.r.snaps), nil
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
	case strings.Contains(args, " ps -q db"):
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

func TestDrillOneSnapshot(t *testing.T) {
	e := newEnv(t)
	e.snapshot("aaaa0001", backup.KindVolume, "uploads", time.Hour)
	e.snapshot("bbbb0001", backup.KindVolume, "pgdata", time.Hour)
	d := e.runManual("bbbb0001")
	if len(d.Targets) != 1 || d.Targets[0].Target != "pgdata" {
		t.Errorf("drill = %+v", d)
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

func TestDueAndOverdue(t *testing.T) {
	app := store.App{RestoreDrillDays: 7}
	week := testNow.Add(-7 * 24 * time.Hour)
	almost := testNow.Add(-7*24*time.Hour + 30*time.Minute)
	recent := testNow.Add(-6 * 24 * time.Hour)
	for _, c := range []struct {
		last *time.Time
		want bool
	}{{nil, true}, {&week, true}, {&almost, true}, {&recent, false}} {
		if got := Due(app, c.last, testNow); got != c.want {
			t.Errorf("Due(%v) = %v, want %v", c.last, got, c.want)
		}
	}
	if Due(store.App{RestoreDrillDays: 0}, nil, testNow) {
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

func TestRecoverRemovesLeftovers(t *testing.T) {
	e := newEnv(t)
	d, err := e.st.StartRestoreDrill(context.Background(), e.app.ID, store.DrillTriggerScheduled, testNow)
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
	e.s.Recover(context.Background())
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
