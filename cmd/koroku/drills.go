package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/tricknotes/koroku/internal/api"
	"github.com/tricknotes/koroku/internal/backup"
	"github.com/tricknotes/koroku/internal/compose"
	"github.com/tricknotes/koroku/internal/drill"
	"github.com/tricknotes/koroku/internal/store"
)

// drillManager is the part of *backup.Manager restore drills use.
type drillManager interface {
	BeginDrill(ctx context.Context) (*backup.Drill, error)
}

// drillRepository adapts the backup manager to the drill service
// (ARCHITECTURE 10.12).
type drillRepository struct{ manager drillManager }

func (r drillRepository) BeginDrill(ctx context.Context) (drill.Session, error) {
	d, err := r.manager.BeginDrill(ctx)
	if err != nil {
		return nil, err
	}
	return drillSession{d: d}, nil
}

type drillSession struct{ d *backup.Drill }

func (s drillSession) Snapshots(ctx context.Context, app store.App) ([]backup.Snapshot, error) {
	return s.d.Snapshots(ctx, toBackupApp(app))
}

func (s drillSession) RestoreVolume(ctx context.Context, app store.App, snapshotID, dir string) (backup.VolumeCheck, error) {
	return s.d.RestoreVolume(ctx, toBackupApp(app), snapshotID, dir)
}

func (s drillSession) ReadDump(ctx context.Context, app store.App, snapshotID string, w io.Writer) error {
	return s.d.ReadDump(ctx, toBackupApp(app), snapshotID, w)
}

func (s drillSession) Close() { s.d.Close() }

// drillAPI adapts the drill service to the API, whose errors it speaks.
type drillAPI struct{ service *drill.Service }

func (d drillAPI) Start(ctx context.Context, app store.App, snapshotID string) (store.RestoreDrill, error) {
	rec, err := d.service.Start(ctx, app, snapshotID)
	switch {
	case errors.Is(err, drill.ErrBusy):
		return rec, fmt.Errorf("%w: %w", api.ErrBackupBusy, err)
	case errors.Is(err, drill.ErrSnapshotNotFound), errors.Is(err, backup.ErrSnapshotNotFound):
		return rec, fmt.Errorf("%w: %w", api.ErrSnapshotNotFound, err)
	case errors.Is(err, drill.ErrNoBackups):
		return rec, fmt.Errorf("%w: %w", api.ErrNoBackups, err)
	case errors.Is(err, drill.ErrNothingToDrill):
		return rec, fmt.Errorf("%w: %w", api.ErrNothingToDrill, err)
	}
	return rec, err
}

func (d drillAPI) NextDrill(app store.App, lastStart *time.Time, now time.Time) *time.Time {
	return d.service.NextDrill(app, lastStart, now)
}

func (d drillAPI) LogPath(slug string, id int64) string { return d.service.LogPath(slug, id) }

// drillMemoryBytes reads backup.drill_memory, which the configuration has
// already checked; a value that cannot be read falls back to 1 GiB.
func drillMemoryBytes(value string) int64 {
	if n, ok := compose.ParseMemory(value); ok && n > 0 {
		return n
	}
	return 1 << 30
}
