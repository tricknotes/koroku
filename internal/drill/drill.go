// Package drill runs restore drills (ARCHITECTURE 10.12): the newest
// snapshots of an app are restored where nothing of production can be
// reached, to find out whether they can be restored at all.
//
// A volume snapshot is written to a scratch directory and verified by
// restic. A dump snapshot is loaded by the app's load hook in a throwaway
// Compose project built from the hook's service (compose.DrillProject):
// its own name, an internal network, new volumes, bounded CPU and memory.
// Without a load hook the dump is only read out of the repository.
//
// The drill holds the backup repository for its whole length, like a
// backup run, and takes no lock of the app: it never touches the app's
// containers, volumes or networks.
package drill

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tricknotes/koroku/internal/backup"
	"github.com/tricknotes/koroku/internal/clock"
	"github.com/tricknotes/koroku/internal/compose"
	"github.com/tricknotes/koroku/internal/drain"
	"github.com/tricknotes/koroku/internal/health"
	"github.com/tricknotes/koroku/internal/runner"
	"github.com/tricknotes/koroku/internal/secrets"
	"github.com/tricknotes/koroku/internal/store"
)

var (
	// ErrNotConfigured is returned when backups are not configured.
	ErrNotConfigured = errors.New("backups are not configured")
	// ErrBusy is returned when another backup operation holds the
	// repository, and right after a start of koroku, while what interrupted
	// drills left on the host is being removed (Recover).
	ErrBusy = errors.New("another backup operation is in progress")
	// ErrNoBackups is returned while the repository does not exist: no
	// backup has run yet.
	ErrNoBackups = errors.New("there is no backup to restore yet")
	// ErrNothingToDrill is returned for an app with no volume and no dump
	// hook.
	ErrNothingToDrill = errors.New("the app has nothing to restore: no volume and no dump hook")
	// ErrSnapshotNotFound is returned for a snapshot ID that is no volume
	// or dump snapshot of the app.
	ErrSnapshotNotFound = errors.New("snapshot not found")
)

// Repository opens the backup repository for a drill.
type Repository interface {
	// BeginDrill holds the repository until Session.Close. Its error
	// matches backup.ErrBusy when another operation holds it.
	BeginDrill(ctx context.Context) (Session, error)
}

// Session is the repository held for one drill.
type Session interface {
	// Snapshots lists the volume and dump snapshots of the app, newest
	// first.
	Snapshots(ctx context.Context, app store.App) ([]backup.Snapshot, error)
	// RestoreVolume writes a volume snapshot into an empty dir and
	// verifies it.
	RestoreVolume(ctx context.Context, app store.App, snapshotID, dir string) (backup.VolumeCheck, error)
	// ReadDump streams a dump snapshot to w.
	ReadDump(ctx context.Context, app store.App, snapshotID string, w io.Writer) error
	Close()
}

// Releases is what a drill needs of the deploy engine.
type Releases interface {
	// ReleaseConfig returns the merged, resolved configuration of the
	// app's current release and its directory.
	ReleaseConfig(ctx context.Context, app store.App) (compose.Project, string, error)
	// OutputMasker knows the values of the app's variables.
	OutputMasker(ctx context.Context, app store.App) (*secrets.Masker, error)
}

// DiskSpace describes the filesystem of the scratch directory in bytes.
// Usable is what df counts as the size: used plus available to non-root.
type DiskSpace struct {
	Available uint64
	Used      uint64
	Usable    uint64
}

// Options are the dependencies and settings of a Service.
type Options struct {
	Store *store.Store
	// Repository is nil when backups are not configured.
	Repository Repository
	Releases   Releases
	Runner     runner.Runner
	Clock      clock.Clock
	Logger     *slog.Logger

	// AppsDir holds the apps' directories; the log of a drill is
	// <AppsDir>/<slug>/restore-drills/<id>.log.
	AppsDir string
	// WorkDir is the scratch directory (<data_dir>/restore-drills). It
	// must be on the data disk; it is emptied at startup.
	WorkDir string
	// Limits bound the container of a dump drill.
	Limits compose.DrillLimits
	// DiskLimitPercent is the disk usage a drill may not push the data
	// disk beyond (the deploy limit).
	DiskLimitPercent float64

	// VolumeNames lists the app's volumes as the backup sees them.
	VolumeNames func(ctx context.Context, app store.App) ([]string, error)
	// MemAvailable reads MemAvailable of the host. Nil skips the check.
	MemAvailable func() (uint64, error)
	// Disk measures the filesystem of a path. Default: statfs.
	Disk func(path string) (DiskSpace, error)
	// DiskPoll is how often the disk is measured while a dump is loaded.
	// Default 5s.
	DiskPoll time.Duration
	// Settle is the wait after starting a service without a healthcheck.
	// Default 20s.
	Settle time.Duration
	// TargetTimeout bounds one target. Default 2h.
	TargetTimeout time.Duration

	// Hour is the local hour of the scheduled drills, in Location.
	Hour     int
	Location *time.Location
	// Window is how long after Hour scheduled drills may still start.
	// Default 4h.
	Window time.Duration
	// PollInterval is how often the schedule looks at the clock. Default
	// 30s.
	PollInterval time.Duration
	// Heartbeat is the schedule loop for koroku's liveness. Nil tracks
	// nothing.
	Heartbeat *health.Loop
}

// Service starts drills by hand and on a schedule.
type Service struct {
	opts Options

	mu   sync.Mutex
	base context.Context
	// removing is open while Recover removes what interrupted drills left
	// on the host.
	removing chan struct{}
}

// New returns a Service. It runs nothing.
func New(opts Options) (*Service, error) {
	if opts.Store == nil || opts.Runner == nil {
		return nil, errors.New("drill: Store and Runner are required")
	}
	if !filepath.IsAbs(opts.WorkDir) || !filepath.IsAbs(opts.AppsDir) {
		return nil, errors.New("drill: WorkDir and AppsDir must be absolute")
	}
	if opts.Clock == nil {
		opts.Clock = clock.System{}
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.Disk == nil {
		opts.Disk = statfs
	}
	if opts.DiskPoll == 0 {
		opts.DiskPoll = 5 * time.Second
	}
	if opts.Settle == 0 {
		opts.Settle = 20 * time.Second
	}
	if opts.TargetTimeout == 0 {
		opts.TargetTimeout = 2 * time.Hour
	}
	if opts.Window == 0 {
		opts.Window = 4 * time.Hour
	}
	if opts.PollInterval == 0 {
		opts.PollInterval = 30 * time.Second
	}
	if opts.Location == nil {
		opts.Location = time.UTC
	}
	if opts.Limits.CPUs <= 0 {
		opts.Limits.CPUs = 1
	}
	if opts.Limits.MemoryBytes <= 0 {
		opts.Limits.MemoryBytes = 1 << 30
	}
	if opts.DiskLimitPercent <= 0 {
		opts.DiskLimitPercent = 85
	}
	return &Service{opts: opts}, nil
}

// Configured reports whether drills can run at all.
func (s *Service) Configured() bool { return s.opts.Repository != nil }

// LogPath is the log of one drill.
func (s *Service) LogPath(slug string, id int64) string {
	return filepath.Join(s.opts.AppsDir, slug, "restore-drills", strconv.FormatInt(id, 10)+".log")
}

// projectPrefix starts the name of every drill project. It is not
// "koroku-", the prefix of every app's project.
const projectPrefix = compose.DrillProjectPrefix

// Name names drill id of the app slug: it is the value of the drill label
// on the drill project's containers and volumes.
func Name(slug string, id int64) string { return slug + "-" + strconv.FormatInt(id, 10) }

// ProjectName is the Compose project of the dump drill id of the app slug.
// It carries the slug so that koroku only ever removes the drill projects
// of its own apps, also when another koroku shares the Docker host.
func ProjectName(slug string, id int64) string { return projectPrefix + Name(slug, id) }

// parseName splits a drill name into the app's slug and the drill's ID.
func parseName(name string) (slug string, id int64, ok bool) {
	i := strings.LastIndexByte(name, '-')
	if i <= 0 {
		return "", 0, false
	}
	id, err := strconv.ParseInt(name[i+1:], 10, 64)
	if err != nil || id <= 0 || Name(name[:i], id) != name {
		return "", 0, false
	}
	return name[:i], id, true
}

// Start begins a manual drill of the app in the background and returns its
// record. With snapshotID only that snapshot is restored; otherwise the
// newest snapshot of every target.
func (s *Service) Start(ctx context.Context, app store.App, snapshotID string) (store.RestoreDrill, error) {
	job, err := s.prepare(ctx, app, store.DrillTriggerManual, snapshotID)
	if err != nil {
		return store.RestoreDrill{}, err
	}
	go job.run(s.baseContext())
	return job.record, nil
}

// RunScheduled runs a scheduled drill of the app to its end. ok is false
// when the app had nothing to drill.
func (s *Service) RunScheduled(ctx context.Context, app store.App) (drill store.RestoreDrill, ok bool, err error) {
	job, err := s.prepare(ctx, app, store.DrillTriggerScheduled, "")
	if errors.Is(err, ErrNothingToDrill) || errors.Is(err, ErrNoBackups) {
		return store.RestoreDrill{}, false, nil
	}
	if err != nil {
		return store.RestoreDrill{}, false, err
	}
	job.run(ctx)
	drill, err = s.opts.Store.GetRestoreDrill(context.WithoutCancel(ctx), job.record.ID)
	return drill, true, err
}

func (s *Service) baseContext() context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.base == nil {
		return context.Background()
	}
	return s.base
}

// planned is one target of a drill and the snapshot it restores (nil when
// there is none).
type planned struct {
	kind   backup.Kind
	target string
	snap   *backup.Snapshot
}

// job is one drill between its record and its end.
type job struct {
	s      *Service
	app    store.App
	record store.RestoreDrill
	// sess and plan are unset when the drill failed before its targets:
	// startErr says why.
	sess     Session
	plan     []planned
	startErr error
}

// prepare holds the repository, picks the snapshots and records the drill.
// A repository that cannot be opened or listed is what a drill is there to
// find, so that is a recorded drill that failed, not an error.
func (s *Service) prepare(ctx context.Context, app store.App, trigger, snapshotID string) (*job, error) {
	if s.opts.Repository == nil {
		return nil, ErrNotConfigured
	}
	if s.removingLeftovers() {
		return nil, fmt.Errorf("%w: what interrupted drills left on the host is being removed", ErrBusy)
	}
	record := func(sess Session, plan []planned, startErr error) (*job, error) {
		scope := store.DrillScopeAll
		if snapshotID != "" {
			scope = store.DrillScopeSnapshot
		}
		record, err := s.opts.Store.StartRestoreDrill(ctx, app.ID, trigger, scope, s.opts.Clock.Now())
		if err != nil {
			if sess != nil {
				sess.Close()
			}
			return nil, err
		}
		return &job{s: s, app: app, record: record, sess: sess, plan: plan, startErr: startErr}, nil
	}
	sess, err := s.opts.Repository.BeginDrill(ctx)
	switch {
	case errors.Is(err, backup.ErrBusy):
		return nil, fmt.Errorf("%w: %w", ErrBusy, err)
	case errors.Is(err, backup.ErrNoRepository):
		return nil, fmt.Errorf("%w: %w", ErrNoBackups, err)
	case errors.Is(err, drain.ErrDraining), err != nil && ctx.Err() != nil:
		return nil, err
	case err != nil:
		return record(nil, nil, fmt.Errorf("open the backup repository: %w", err))
	}
	plan, err := s.plan(ctx, sess, app, snapshotID)
	switch {
	case errors.Is(err, ErrSnapshotNotFound), errors.Is(err, ErrNothingToDrill), err != nil && ctx.Err() != nil:
		sess.Close()
		return nil, err
	case err != nil:
		sess.Close()
		return record(nil, nil, err)
	}
	if trigger == store.DrillTriggerScheduled && !hasSnapshot(plan) {
		// An app that has no backup at all is warned about by the backups
		// themselves; a drill would only repeat it every day.
		sess.Close()
		return nil, ErrNothingToDrill
	}
	return record(sess, plan, nil)
}

func hasSnapshot(plan []planned) bool {
	for _, p := range plan {
		if p.snap != nil {
			return true
		}
	}
	return false
}

// plan picks the snapshot of every target, or the one asked for.
func (s *Service) plan(ctx context.Context, sess Session, app store.App, snapshotID string) ([]planned, error) {
	snaps, err := sess.Snapshots(ctx, app)
	if err != nil {
		return nil, fmt.Errorf("list the snapshots of %s: %w", app.Slug, err)
	}
	if snapshotID != "" {
		for i, snap := range snaps {
			if snap.ID == snapshotID || (len(snapshotID) >= 8 && strings.HasPrefix(snap.ID, snapshotID)) {
				return []planned{{kind: snap.Kind, target: snap.Target, snap: &snaps[i]}}, nil
			}
		}
		return nil, ErrSnapshotNotFound
	}
	var targets []planned
	if s.opts.VolumeNames != nil {
		names, err := s.opts.VolumeNames(ctx, app)
		if err != nil {
			return nil, fmt.Errorf("list the volumes of %s: %w", app.Slug, err)
		}
		for _, name := range names {
			if !slices.Contains(app.BackupExcludeVolumes, name) {
				targets = append(targets, planned{kind: backup.KindVolume, target: name})
			}
		}
	}
	if app.DumpHookService != "" && app.DumpHookCommand != "" {
		targets = append(targets, planned{kind: backup.KindDump, target: app.DumpHookService})
	}
	if len(targets) == 0 {
		return nil, ErrNothingToDrill
	}
	for i := range targets {
		for j, snap := range snaps { // newest first
			if snap.Kind == targets[i].kind && snap.Target == targets[i].target {
				targets[i].snap = &snaps[j]
				break
			}
		}
	}
	return targets, nil
}

// run restores every target and records the outcome. It always releases
// the repository and removes the scratch directory.
func (j *job) run(ctx context.Context) {
	s := j.s
	logger := s.opts.Logger.With("app", j.app.Slug, "drill", j.record.ID)
	if j.sess != nil {
		defer j.sess.Close()
	}
	work := filepath.Join(s.opts.WorkDir, strconv.FormatInt(j.record.ID, 10))
	defer func() { _ = os.RemoveAll(work) }()

	masker := secrets.NewMasker()
	var maskErr error
	if s.opts.Releases != nil {
		var m *secrets.Masker
		if m, maskErr = s.opts.Releases.OutputMasker(ctx, j.app); maskErr == nil && m != nil {
			masker = m
		}
	}
	log, err := openLog(s.LogPath(j.app.Slug, j.record.ID), masker, s.opts.Clock.Now)
	if err != nil {
		s.finish(ctx, j.record.ID, err.Error(), nil, masker)
		logger.Error("restore drill could not open its log", "error", err)
		return
	}
	defer log.Close()

	fail := func(err error) {
		msg := masker.Mask(err.Error())
		log.Step(stepFailed, "Drill failed: %s", msg)
		s.finish(ctx, j.record.ID, msg, nil, masker)
		logger.Error("restore drill failed", "error", msg)
	}
	if maskErr != nil {
		// Without the values, command output could show them.
		fail(fmt.Errorf("read the variables of %s to hide them: %w", j.app.Slug, maskErr))
		return
	}
	log.Step(stepCheck, "Restore drill of %s", j.app.Slug)
	if j.startErr != nil {
		fail(j.startErr)
		return
	}
	if err := os.MkdirAll(work, 0o700); err != nil {
		fail(fmt.Errorf("create the scratch directory: %w", err))
		return
	}
	if s.opts.Repository != nil {
		log.Printf("Nothing of %s is touched: snapshots are restored into a scratch directory and an isolated project.", j.app.Slug)
	}

	results := make([]store.DrillTarget, 0, len(j.plan))
	for _, p := range j.plan {
		tctx, cancel := context.WithTimeout(ctx, s.opts.TargetTimeout)
		var res store.DrillTarget
		if p.kind == backup.KindVolume {
			res = j.volume(tctx, p, work, log)
		} else {
			res = j.dump(tctx, p, work, log)
		}
		cancel()
		res.Message = clip(masker.Mask(res.Message), 600)
		results = append(results, res)
		log.Printf("Result: %s %s: %s %s", res.Kind, res.Target, res.Status, res.Message)
	}
	status := store.WorstDrillStatus(results)
	if status == store.DrillFailed {
		log.Step(stepFailed, "Restore drill failed")
	} else {
		log.Step(stepDone, "Restore drill %s", status)
	}
	s.finish(ctx, j.record.ID, "", results, masker)
	logger.Info("restore drill finished", "status", status)
}

// finish records the end of a drill even when ctx was canceled.
func (s *Service) finish(ctx context.Context, id int64, errMsg string, targets []store.DrillTarget, masker *secrets.Masker) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if errMsg != "" {
		errMsg = clip(masker.Mask(errMsg), 1000)
	}
	if err := s.opts.Store.FinishRestoreDrill(ctx, id, errMsg, targets, s.opts.Clock.Now()); err != nil {
		s.opts.Logger.Error("recording the end of a restore drill failed", "drill", id, "error", err)
	}
}

// staleAfter is how old the restored snapshot of a target may be before
// the drill warns; 0 means its age is not judged.
func staleAfter(app store.App, kind backup.Kind) time.Duration {
	if kind == backup.KindVolume {
		return 48 * time.Hour
	}
	switch {
	case app.DesiredState != store.DesiredRunning:
		// A stopped app takes no dumps.
		return 0
	case app.SleepingSince != nil:
		return 48 * time.Hour
	}
	hours := app.DumpIntervalHours
	if hours <= 0 || hours > 24 {
		hours = 24
	}
	return 2 * time.Duration(hours) * time.Hour
}

// markStale turns a restored target into a warning when its snapshot is
// too old. A snapshot the user picked says nothing about how old the
// newest one is.
func (j *job) markStale(res *store.DrillTarget, p planned) {
	limit := staleAfter(j.app, p.kind)
	if j.record.Scope == store.DrillScopeSnapshot || limit == 0 || res.Status != store.DrillSucceeded || p.snap == nil {
		return
	}
	age := j.s.opts.Clock.Now().Sub(p.snap.Time)
	if age > limit {
		res.Status = store.DrillWarning
		res.Reason = store.DrillReasonStale
		res.Message = fmt.Sprintf("the newest snapshot is %s old (more than %s)", age.Round(time.Hour), limit)
	}
}

func newTarget(p planned) store.DrillTarget {
	t := store.DrillTarget{Kind: string(p.kind), Target: p.target}
	if p.snap != nil {
		t.SnapshotID = p.snap.ID
		at := p.snap.Time
		t.SnapshotTime = &at
	}
	return t
}

// noSnapshot is the result of a target without any snapshot.
func noSnapshot(t store.DrillTarget, what string) store.DrillTarget {
	t.Status = store.DrillFailed
	t.Reason = store.DrillReasonNoSnapshot
	t.Message = "there is no snapshot of " + what
	return t
}

func failed(t store.DrillTarget, err error) store.DrillTarget {
	t.Status = store.DrillFailed
	t.Reason = store.DrillReasonError
	t.Message = err.Error()
	return t
}

const diskMargin = 1 << 30

// diskShort reports whether writing need more bytes would leave the data
// disk too full: less than a margin free, or beyond the deploy limit. A
// disk that cannot be measured is not judged.
func (s *Service) diskShort(work string, need uint64) bool {
	space, err := s.opts.Disk(work)
	if err != nil {
		return false
	}
	after := float64(space.Used+need) / float64(max(space.Usable, 1)) * 100
	return space.Available < need+diskMargin || after > s.opts.DiskLimitPercent
}

// volume restores one volume snapshot into the scratch directory.
func (j *job) volume(ctx context.Context, p planned, work string, log *drillLog) store.DrillTarget {
	s := j.s
	t := newTarget(p)
	started := s.opts.Clock.Now()
	defer func() { t.Duration = s.opts.Clock.Now().Sub(started) }()
	log.Step(stepVolume, "Volume %s", p.target)
	if p.snap == nil {
		return noSnapshot(t, "volume "+p.target)
	}
	log.Printf("Snapshot %s, taken %s, %s.", p.snap.ID, p.snap.Time.UTC().Format(time.RFC3339), formatBytes(p.snap.Size))
	if s.diskShort(work, uint64(max(p.snap.Size, 0))) {
		t.Status = store.DrillWarning
		t.Reason = store.DrillReasonDisk
		t.Message = fmt.Sprintf("not restored: %s would leave too little space on the data disk", formatBytes(p.snap.Size))
		log.Printf("Skipped: %s.", t.Message)
		return t
	}
	dir := filepath.Join(work, "volume-"+p.target)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return failed(t, fmt.Errorf("create the scratch directory: %w", err))
	}
	defer func() { _ = os.RemoveAll(dir) }()
	check, err := j.sess.RestoreVolume(ctx, j.app, p.snap.ID, dir)
	if err != nil {
		return failed(t, err)
	}
	t.Status = store.DrillSucceeded
	t.Check = store.DrillCheckRestored
	t.Files, t.Bytes = check.Files, check.Bytes
	log.Printf("Restored and verified %d files, %s.", check.Files, formatBytes(check.Bytes))
	j.markStale(&t, p)
	return t
}

// dump loads one dump snapshot into an isolated project, or only reads it
// when that is not possible.
func (j *job) dump(ctx context.Context, p planned, work string, log *drillLog) store.DrillTarget {
	s, app := j.s, j.app
	t := newTarget(p)
	started := s.opts.Clock.Now()
	defer func() { t.Duration = s.opts.Clock.Now().Sub(started) }()
	log.Step(stepDump, "Dump of %s", p.target)
	if p.snap == nil {
		return noSnapshot(t, "the dump of "+p.target)
	}
	log.Printf("Snapshot %s, taken %s, %s.", p.snap.ID, p.snap.Time.UTC().Format(time.RFC3339), formatBytes(p.snap.Size))

	// readOnly reads the dump and nothing more: why says why the load was
	// not tried, warn whether that deserves a warning.
	readOnly := func(reason, why string, warn bool) store.DrillTarget {
		log.Printf("Reading the dump only: %s.", why)
		n, err := j.read(ctx, p)
		if err != nil {
			return failed(t, err)
		}
		t.Bytes, t.Check, t.Reason, t.Message = n, store.DrillCheckRead, reason, why
		t.Status = store.DrillSucceeded
		if warn {
			t.Status = store.DrillWarning
		}
		log.Printf("Read %s.", formatBytes(n))
		j.markStale(&t, p)
		return t
	}

	switch {
	case app.LoadHookService == "" || app.LoadHookCommand == "":
		return readOnly(store.DrillReasonNoLoadHook, "the app has no load hook", false)
	case app.CurrentDeploymentID == nil || s.opts.Releases == nil:
		return readOnly(store.DrillReasonNotDeployed, "the app has no current release to start the load hook's service from", false)
	}
	project, dir, err := s.opts.Releases.ReleaseConfig(ctx, app)
	if err != nil {
		return readOnly(store.DrillReasonNotDeployed, "the files of the current release cannot be read: "+err.Error(), false)
	}
	spec, err := compose.DrillProject(project, app.LiveService(app.LoadHookService), dir, Name(app.Slug, j.record.ID), s.opts.Limits)
	if errors.Is(err, compose.ErrDrillUnsupported) {
		return readOnly(store.DrillReasonUnsupported, err.Error(), true)
	}
	if err != nil {
		return failed(t, err)
	}
	if s.opts.MemAvailable != nil {
		if avail, err := s.opts.MemAvailable(); err == nil && avail < uint64(s.opts.Limits.MemoryBytes) {
			return readOnly(store.DrillReasonMemory,
				fmt.Sprintf("the host has %s of memory available, less than the %s a drill may use", formatBytes(int64(avail)), formatBytes(s.opts.Limits.MemoryBytes)), true)
		}
	}
	// How large the loaded database gets is not known: the dump's own size
	// is the least it takes, and the load is watched from there.
	if s.diskShort(work, uint64(max(p.snap.Size, 0))) {
		return readOnly(store.DrillReasonDisk,
			fmt.Sprintf("loading %s would leave too little space on the data disk", formatBytes(p.snap.Size)), true)
	}
	n, err := j.load(ctx, p, spec, work, log)
	if errors.Is(err, errDiskFull) {
		return readOnly(store.DrillReasonDisk, "the load was stopped: it left too little space on the data disk", true)
	}
	if err != nil {
		t.Bytes = n
		return failed(t, err)
	}
	t.Bytes, t.Check, t.Status = n, store.DrillCheckLoaded, store.DrillSucceeded
	log.Printf("Loaded %s with the load hook.", formatBytes(n))
	j.markStale(&t, p)
	return t
}

// read streams the dump into nothing and counts it.
func (j *job) read(ctx context.Context, p planned) (int64, error) {
	var c counter
	if err := j.sess.ReadDump(ctx, j.app, p.snap.ID, &c); err != nil {
		return c.n, err
	}
	if c.n == 0 {
		return 0, errors.New("the dump is empty")
	}
	return c.n, nil
}

type counter struct{ n int64 }

func (c *counter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	return len(p), nil
}

func statfs(path string) (DiskSpace, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return DiskSpace{}, err
	}
	bs := uint64(st.Bsize)
	used := (st.Blocks - st.Bfree) * bs
	avail := st.Bavail * bs
	return DiskSpace{Available: avail, Used: used, Usable: used + avail}, nil
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "..."
}

// formatBytes renders a size for the log: "18.4 MB".
func formatBytes(n int64) string {
	const unit = 1000
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "kMGTPE"[exp])
}
