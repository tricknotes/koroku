package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// A restore drill (ARCHITECTURE 10.12) writes the newest snapshots of an app
// to a place nothing of production can reach, to find out whether they can
// be restored at all. This file holds the repository side: the drill holds
// the repository like a backup run, so that no prune removes the data it
// reads, and it reads with the drill key when there is one.

// Drill holds the repository for one restore drill. Close releases it.
type Drill struct {
	m       *Manager
	release func()
}

// BeginDrill claims the repository for a restore drill. The error matches
// ErrBusy when another backup operation holds it, and drain.ErrDraining
// while koroku drains for an update. It fails with ErrNoRepository when
// there is no repository to drill.
func (m *Manager) BeginDrill(ctx context.Context) (*Drill, error) {
	release, err := m.begin(OpDrill, "")
	if err != nil {
		return nil, err
	}
	if err := m.ensureRepository(ctx, false); err != nil {
		release()
		return nil, err
	}
	return &Drill{m: m, release: release}, nil
}

// Close releases the repository. It may be called more than once.
func (d *Drill) Close() {
	if d.release != nil {
		d.release()
		d.release = nil
	}
}

// Snapshots lists the volume and dump snapshots of the app, newest first.
func (d *Drill) Snapshots(ctx context.Context, app App) ([]Snapshot, error) {
	return d.m.Snapshots(ctx, app)
}

// VolumeCheck is what a drill learned of a restored volume snapshot.
type VolumeCheck struct {
	// Files is the number of regular files written; Bytes their size.
	Files int64
	Bytes int64
}

// RestoreVolume writes a volume snapshot of the app into dir, which must be
// an empty directory, and has restic read every written file back to check
// it against the snapshot (--verify). It counts what was written and leaves
// the files in place; removing them is the caller's. The error matches
// ErrSnapshotNotFound when the ID is not a volume snapshot of this app.
func (d *Drill) RestoreVolume(ctx context.Context, app App, snapshotID, dir string) (VolumeCheck, error) {
	m := d.m
	if err := app.validate(); err != nil {
		return VolumeCheck{}, err
	}
	rec, err := m.appRecord(ctx, app, snapshotID, KindVolume)
	if err != nil {
		return VolumeCheck{}, err
	}
	if !filepath.IsAbs(dir) {
		return VolumeCheck{}, fmt.Errorf("backup: the drill directory %q is not absolute", dir)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) > 0 {
		if err == nil {
			err = errors.New("not empty")
		}
		return VolumeCheck{}, fmt.Errorf("backup: the drill directory %s: %w", dir, err)
	}
	err = m.restic(ctx, resticCall{
		args:    append(d.lockArgs("restore", "--verify", "--target", dir), rec.ID),
		timeout: m.opts.Timeouts.Restore,
		drill:   true,
	})
	if err != nil {
		return VolumeCheck{}, fmt.Errorf("restore snapshot %s: %w", shortID(rec.ID), err)
	}
	return countFiles(dir)
}

// ReadDump streams a dump snapshot of the app to w, the way WriteDump does
// for a download, but with the drill key. The error matches
// ErrSnapshotNotFound when the ID is not a dump snapshot of this app.
func (d *Drill) ReadDump(ctx context.Context, app App, snapshotID string, w io.Writer) error {
	m := d.m
	f, err := m.LookupDump(ctx, app, snapshotID)
	if err != nil {
		return err
	}
	err = m.restic(ctx, resticCall{
		args:    append(d.lockArgs("dump"), f.snapshotID, f.path),
		stdout:  w,
		timeout: m.opts.Timeouts.Restore,
		drill:   true,
	})
	if err != nil {
		return fmt.Errorf("read dump %s: %w", f.Name, err)
	}
	return nil
}

// ReadOnly reports whether the drill reads with a key that cannot write.
func (d *Drill) ReadOnly() bool { return d.m.opts.Repository.readOnlyDrills() }

// lockArgs starts the arguments of a drill command: restic waits for a lock
// like everywhere else, unless the drill key cannot lock at all.
func (d *Drill) lockArgs(subcommand string, more ...string) []string {
	args := []string{subcommand}
	if !d.m.opts.Repository.readOnlyDrills() {
		args = append(args, "--retry-lock", d.m.lockWait())
	}
	return append(args, more...)
}

// countFiles counts the regular files below dir and their size.
func countFiles(dir string) (VolumeCheck, error) {
	var c VolumeCheck
	err := filepath.WalkDir(dir, func(_ string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !e.Type().IsRegular() {
			return nil
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		c.Files++
		c.Bytes += info.Size()
		return nil
	})
	if err != nil {
		return VolumeCheck{}, fmt.Errorf("count the restored files: %w", err)
	}
	return c, nil
}
