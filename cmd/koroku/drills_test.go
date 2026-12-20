package main

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/tricknotes/koroku/internal/api"
	"github.com/tricknotes/koroku/internal/backup"
	"github.com/tricknotes/koroku/internal/config"
	"github.com/tricknotes/koroku/internal/drill"
	"github.com/tricknotes/koroku/internal/runner"
	"github.com/tricknotes/koroku/internal/store"
)

type drillManagerFunc func(context.Context) (*backup.Drill, error)

func (f drillManagerFunc) BeginDrill(ctx context.Context) (*backup.Drill, error) { return f(ctx) }

// The API answers a drill that cannot start with a refusal the console has
// words for, not with an internal error.
func TestDrillAPIRefusals(t *testing.T) {
	st, err := store.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	app, err := st.CreateApp(context.Background(), store.App{
		Slug: "blog", RepoFullName: "octo/blog", DefaultBranch: "main", WebService: "web", WebPort: 3000,
		HealthcheckPath: "/", DesiredState: store.DesiredRunning,
	}, 20000, 20999, time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		begin error
		want  error
	}{
		{backup.ErrBusy, api.ErrBackupBusy},
		{fmt.Errorf("check the repository: %w", backup.ErrNoRepository), api.ErrNoBackups},
	} {
		dir := t.TempDir()
		service, err := drill.New(drill.Options{
			Store: st, Runner: &runner.Fake{}, AppsDir: dir, WorkDir: dir,
			Repository: drillRepository{manager: drillManagerFunc(func(context.Context) (*backup.Drill, error) {
				return nil, c.begin
			})},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := (drillAPI{service: service}).Start(context.Background(), app, ""); !errors.Is(err, c.want) {
			t.Errorf("Start with %v = %v, want %v", c.begin, err, c.want)
		}
	}
}

func TestMbpsToKiB(t *testing.T) {
	for mbps, want := range map[int]int{0: 0, 50: 6103, 100: 12207} {
		if got := mbpsToKiB(mbps); got != want {
			t.Errorf("mbpsToKiB(%d) = %d, want %d", mbps, got, want)
		}
	}
	if got := backupRepository(config.Default()).DrillDownloadKiB; got != 6103 {
		t.Errorf("the default download limit of drills = %d KiB/s, want 6103 (50 Mbit/s)", got)
	}
}
