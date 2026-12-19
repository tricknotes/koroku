//go:build integration

package drill

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tricknotes/koroku/internal/backup"
	"github.com/tricknotes/koroku/internal/clock"
	"github.com/tricknotes/koroku/internal/compose"
	"github.com/tricknotes/koroku/internal/runner"
	"github.com/tricknotes/koroku/internal/secrets"
	"github.com/tricknotes/koroku/internal/store"
)

// itApp is a PostgreSQL database with a healthcheck, like the apps koroku
// runs. Its data lives in a named volume of the production project.
const itApp = `services:
  db:
    image: postgres:17.10-alpine
    environment:
      POSTGRES_USER: app
      POSTGRES_DB: app
      POSTGRES_PASSWORD: drill-it-password-1
    ports:
      - "127.0.0.1::5432"
    volumes:
      - pgdata:/var/lib/postgresql/data
      - ./init.conf:/etc/koroku-it.conf:ro
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -h 127.0.0.1 -U app -d app"]
      interval: 1s
      timeout: 5s
      retries: 60
volumes:
  pgdata:
`

// managerRepo adapts a real backup.Manager to Repository, as the serve
// command does.
type managerRepo struct{ m *backup.Manager }

func (r managerRepo) BeginDrill(ctx context.Context) (Session, error) {
	d, err := r.m.BeginDrill(ctx)
	if err != nil {
		return nil, err
	}
	return managerSession{d: d}, nil
}

type managerSession struct{ d *backup.Drill }

func itBackupApp(app store.App) backup.App {
	return backup.App{Slug: app.Slug, Project: app.ProjectName(), DumpService: "db", DumpCommand: app.DumpHookCommand}
}

func (s managerSession) Snapshots(ctx context.Context, app store.App) ([]backup.Snapshot, error) {
	return s.d.Snapshots(ctx, itBackupApp(app))
}

func (s managerSession) RestoreVolume(ctx context.Context, app store.App, id, dir string) (backup.VolumeCheck, error) {
	return s.d.RestoreVolume(ctx, itBackupApp(app), id, dir)
}

func (s managerSession) ReadDump(ctx context.Context, app store.App, id string, w io.Writer) error {
	return s.d.ReadDump(ctx, itBackupApp(app), id, w)
}

func (s managerSession) Close() { s.d.Close() }

// composeReleases reads the configuration of the production project with
// the real `docker compose config`.
type composeReleases struct{ project, dir string }

func (c composeReleases) ReleaseConfig(ctx context.Context, _ store.App) (compose.Project, string, error) {
	out, err := runner.Output(ctx, runner.Exec{}, runner.Cmd{Name: "docker", Dir: c.dir,
		Args: []string{"compose", "-p", c.project, "config", "--format", "json"}})
	if err != nil {
		return compose.Project{}, "", err
	}
	p, err := compose.ParseProject(out)
	return p, c.dir, err
}

func (c composeReleases) OutputMasker(context.Context, store.App) (*secrets.Masker, error) {
	return secrets.NewMasker("drill-it-password-1"), nil
}

func TestDrillLoadsADumpInIsolation(t *testing.T) {
	for _, tool := range []string{"docker", "restic"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skip("Docker is not running")
	}
	ctx := context.Background()
	buf := make([]byte, 4)
	_, _ = rand.Read(buf)
	slug := "it-drill-" + hex.EncodeToString(buf)
	project := "koroku-" + slug

	release := t.TempDir()
	for name, content := range map[string]string{"compose.yaml": itApp, "init.conf": "# read-only configuration\n"} {
		if err := os.WriteFile(filepath.Join(release, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	docker := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("docker", args...)
		cmd.Dir = release
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("docker %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	t.Cleanup(func() {
		_ = exec.Command("docker", "compose", "-p", project, "down", "--volumes", "--timeout", "1").Run()
	})
	docker("compose", "-p", project, "up", "-d", "--wait")
	psql := func(query string) string {
		t.Helper()
		return docker("compose", "-p", project, "exec", "-T", "db", "psql", "-U", "app", "-d", "app", "-tA", "-c", query)
	}
	psql("CREATE TABLE posts (id int PRIMARY KEY, title text); INSERT INTO posts VALUES (1, 'first'), (2, 'second')")

	// A real restic repository with the dump of the production database.
	dir := t.TempDir()
	password := filepath.Join(dir, "restic.key")
	if err := os.WriteFile(password, []byte("drill-it-repository\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	manager, err := backup.New(backup.Options{
		Repository: backup.Repository{Path: filepath.Join(dir, "repo"), PasswordFile: password, CacheDir: filepath.Join(dir, "cache")},
		Runner:     runner.Exec{},
	})
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	app, err := st.CreateApp(ctx, store.App{Slug: slug, RepoFullName: "octo/" + slug, DefaultBranch: "main", WebService: "db", WebPort: 5432,
		HealthcheckPath: "/", DesiredState: store.DesiredRunning}, 20000, 20999, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	app.DumpHookService, app.DumpHookCommand = "db", `pg_dump -Fc -Z0 -U "$POSTGRES_USER" "$POSTGRES_DB"`
	// The load hook also checks the isolation: it fails when a request to
	// an address on the internet gets through, and it sees the loaded rows.
	app.LoadHookService = "db"
	app.LoadHookCommand = `pg_restore --clean --if-exists --no-owner -U "$POSTGRES_USER" -d "$POSTGRES_DB" && ` +
		`if wget -q -T 3 -O /dev/null http://1.1.1.1/; then echo "the drill reached the outside" >&2; exit 1; fi && ` +
		`test "$(psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -tA -c 'SELECT count(*) FROM posts')" = 2`
	deployID := int64(1)
	app.CurrentDeploymentID = &deployID
	if _, err := manager.BackupDump(ctx, itBackupApp(app)); err != nil {
		t.Fatalf("BackupDump: %v", err)
	}
	// Production goes on after the backup.
	psql("INSERT INTO posts VALUES (3, 'third')")
	container := docker("compose", "-p", project, "ps", "-q", "db")

	s, err := New(Options{
		Store:       st,
		Repository:  managerRepo{m: manager},
		Releases:    composeReleases{project: project, dir: release},
		Runner:      runner.Exec{},
		Clock:       clock.System{},
		AppsDir:     filepath.Join(dir, "apps"),
		WorkDir:     filepath.Join(dir, "restore-drills"),
		Limits:      compose.DrillLimits{CPUs: 1, MemoryBytes: 512 << 20},
		VolumeNames: func(context.Context, store.App) ([]string, error) { return nil, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	d, err := s.Start(ctx, app, "")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Minute)
	for d.Status == store.DrillRunning {
		if time.Now().After(deadline) {
			t.Fatal("the drill did not finish")
		}
		time.Sleep(time.Second)
		if d, err = st.GetRestoreDrill(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
	}
	log, _ := os.ReadFile(s.LogPath(slug, d.ID))
	if d.Status != store.DrillSucceeded || len(d.Targets) != 1 || d.Targets[0].Check != store.DrillCheckLoaded {
		t.Fatalf("drill = %+v\n%s", d, log)
	}
	if strings.Contains(string(log), "drill-it-password-1") {
		t.Errorf("the log shows the password:\n%s", log)
	}
	t.Logf("drill log:\n%s", log)

	if got := docker("compose", "-p", project, "ps", "-q", "db"); got != container {
		t.Errorf("the production container changed: %s -> %s", container, got)
	}
	if got := psql("SELECT string_agg(title, ',' ORDER BY id) FROM posts"); got != "first,second,third" {
		t.Errorf("production rows = %q", got)
	}
	drillProject := ProjectName(app.Slug, d.ID)
	for _, args := range [][]string{
		{"ps", "-a", "-q", "--filter", "label=com.docker.compose.project=" + drillProject},
		{"volume", "ls", "-q", "--filter", "label=" + compose.DrillLabel + "=" + Name(app.Slug, d.ID)},
		{"network", "ls", "-q", "--filter", "label=com.docker.compose.project=" + drillProject},
	} {
		if out := docker(args...); out != "" {
			t.Errorf("left behind (%v): %s", args, out)
		}
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "restore-drills")); len(entries) != 0 {
		t.Errorf("scratch left behind: %v", entries)
	}
}
