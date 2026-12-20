package drill

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tricknotes/koroku/internal/compose"
	"github.com/tricknotes/koroku/internal/runner"
	"github.com/tricknotes/koroku/internal/store"
)

// upWaitTimeout bounds how long `up --wait` waits for the service to be
// healthy.
const upWaitTimeout = 5 * time.Minute

// cleanupTimeout bounds removing a drill project.
const cleanupTimeout = 2 * time.Minute

// load starts the load hook's service in an isolated project, streams the
// dump into the hook and removes the project again, whatever happened.
func (j *job) load(ctx context.Context, p planned, spec compose.DrillSpec, work string, log *drillLog) (int64, error) {
	s, app := j.s, j.app
	project := ProjectName(app.Slug, j.record.ID)
	file := filepath.Join(work, "compose.json")
	// The file holds the app's variables.
	if err := os.WriteFile(file, spec.File, 0o600); err != nil {
		return 0, fmt.Errorf("write the drill project: %w", err)
	}
	defer func() { _ = os.Remove(file) }()
	defer s.removeProject(context.WithoutCancel(ctx), app.Slug, j.record.ID, file, log)

	log.Printf("Starting service %s alone in project %s: internal network only, no published ports, new volumes, at most %g CPU and %s of memory.",
		spec.Service, project, s.opts.Limits.CPUs, formatBytes(s.opts.Limits.MemoryBytes))
	up := []string{"compose", "-p", project, "-f", file, "up", "-d", "--wait",
		"--wait-timeout", fmt.Sprint(int(upWaitTimeout.Seconds())), "--pull", "never"}
	if err := s.docker(ctx, work, log.Writer("up"), up...); err != nil {
		return 0, fmt.Errorf("start the isolated service: %w", err)
	}
	if !spec.Healthcheck {
		log.Printf("Service %s has no healthcheck; waiting %s for it to start.", spec.Service, s.opts.Settle)
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(s.opts.Settle):
		}
	}
	var ps bytes.Buffer
	if err := s.docker(ctx, work, &ps, "compose", "-p", project, "-f", file, "ps", "-q", "--", spec.Service); err != nil {
		return 0, fmt.Errorf("find the isolated container: %w", err)
	}
	container := strings.TrimSpace(ps.String())
	if container == "" || strings.ContainsAny(container, " \n") {
		return 0, errors.New("the isolated service has no single running container")
	}

	log.Printf("Loading the dump with the load hook: %s", app.LoadHookCommand)
	loadCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	loaded := make(chan struct{})
	defer close(loaded)
	go s.watchDisk(work, loaded, stop)
	n, err := j.pipe(loadCtx, p, container, log)
	if errors.Is(context.Cause(loadCtx), errDiskFull) {
		log.Printf("Stopped the load: the data disk is too full.")
		return n, errDiskFull
	}
	return n, err
}

// errDiskFull stops a load that fills the data disk.
var errDiskFull = errors.New("the data disk is too full")

// watchDisk stops a load, by calling stop with errDiskFull, once the data
// disk is too full, and returns when the load is over. The loaded database
// goes to a new volume on the disk all apps share, and nothing tells
// beforehand how large it gets.
func (s *Service) watchDisk(work string, loaded <-chan struct{}, stop context.CancelCauseFunc) {
	ticker := time.NewTicker(s.opts.DiskPoll)
	defer ticker.Stop()
	for {
		select {
		case <-loaded:
			return
		case <-ticker.C:
			if s.diskShort(work, 0) {
				stop(errDiskFull)
				return
			}
		}
	}
}

// pipe streams the dump into the load hook, which runs inside the drill's
// container. It follows the database copy (ARCHITECTURE 10.6): a dump that
// fails or is empty kills the hook before it sees the end of its input,
// and a hook that ends before it has read everything fails the drill.
func (j *job) pipe(ctx context.Context, p planned, container string, log *drillLog) (int64, error) {
	s, app := j.s, j.app
	pr, pw, err := os.Pipe()
	if err != nil {
		return 0, fmt.Errorf("create pipe: %w", err)
	}
	defer pr.Close()
	defer pw.Close()

	dumpCtx, stopDump := context.WithCancel(ctx)
	defer stopDump()
	loadCtx, stopLoad := context.WithCancel(ctx)
	defer stopLoad()

	w := &pipeWriter{dst: pw, stop: stopDump}
	dumpDone := make(chan error, 1)
	go func() { dumpDone <- j.sess.ReadDump(dumpCtx, app, p.snap.ID, w) }()

	out := log.Writer("load")
	loadDone := make(chan error, 1)
	go func() {
		err := s.opts.Runner.Run(loadCtx, runner.Cmd{
			Name:   "docker",
			Args:   []string{"exec", "-i", container, "sh", "-c", app.LoadHookCommand},
			Stdin:  pr,
			Stdout: out,
			Stderr: out,
		})
		_ = out.Flush()
		loadDone <- err
	}()

	var dumpErr, loadErr error
	select {
	case dumpErr = <-dumpDone:
		if dumpErr != nil || w.n == 0 {
			stopLoad()
			<-loadDone
			if dumpErr != nil {
				return w.n, fmt.Errorf("reading the dump failed: %w", dumpErr)
			}
			return 0, errors.New("the dump is empty")
		}
		_ = pw.Close()
		loadErr = <-loadDone
	case loadErr = <-loadDone:
		if loadErr != nil {
			stopDump()
		}
		_ = pr.Close()
		dumpErr = <-dumpDone
		switch {
		case loadErr != nil:
		case w.refused:
			loadErr = errors.New("it ended before it had read the whole dump")
		case dumpErr != nil:
			return w.n, fmt.Errorf("reading the dump failed: %w", dumpErr)
		case w.n == 0:
			return 0, errors.New("the dump is empty")
		}
	}
	if loadErr != nil {
		return w.n, fmt.Errorf("the load hook failed: %w", loadErr)
	}
	return w.n, nil
}

// pipeWriter passes the dump on and counts it. When the hook takes no more
// (it ended), it stops the dump instead of letting it block.
type pipeWriter struct {
	dst     *os.File
	stop    func()
	n       int64
	refused bool
}

func (w *pipeWriter) Write(p []byte) (int, error) {
	n, err := w.dst.Write(p)
	w.n += int64(n)
	if err != nil {
		w.refused = true
		w.stop()
	}
	return n, err
}

// removeProject takes down drill id of the app slug with its volumes.
// With file set the project is read from it; otherwise from the
// containers' labels. The volumes that carry the drill's label are removed
// as well, in case Compose left one behind.
func (s *Service) removeProject(ctx context.Context, slug string, id int64, file string, log *drillLog) {
	ctx, cancel := context.WithTimeout(ctx, cleanupTimeout)
	defer cancel()
	project := ProjectName(slug, id)
	args := []string{"compose", "-p", project}
	if file != "" {
		if _, err := os.Stat(file); err == nil {
			args = append(args, "-f", file)
		}
	}
	args = append(args, "down", "--volumes", "--remove-orphans", "--timeout", "10")
	var out bytes.Buffer
	if err := s.docker(ctx, "", &out, args...); err != nil {
		s.opts.Logger.Error("removing a drill project failed", "project", project, "error", err)
		if log != nil {
			log.Printf("Removing project %s failed; it is removed again when koroku starts.", project)
		}
	} else if log != nil {
		log.Printf("Removed project %s and its volumes.", project)
	}
	s.removeVolumes(ctx, func(name string) bool { return name == Name(slug, id) })
}

// removeVolumes removes the volumes whose drill label value keep accepts.
func (s *Service) removeVolumes(ctx context.Context, keep func(name string) bool) {
	var out bytes.Buffer
	if err := s.docker(ctx, "", &out, "volume", "ls", "--filter", "label="+compose.DrillLabel,
		"--format", `{{.Name}}\t{{.Label "`+compose.DrillLabel+`"}}`); err != nil {
		s.opts.Logger.Error("listing drill volumes failed", "error", err)
		return
	}
	var names []string
	for _, line := range strings.Split(out.String(), "\n") {
		volume, label, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if ok && volume != "" && keep(label) {
			names = append(names, volume)
		}
	}
	if len(names) == 0 {
		return
	}
	if err := s.docker(ctx, "", &bytes.Buffer{}, append([]string{"volume", "rm", "--"}, names...)...); err != nil {
		s.opts.Logger.Error("removing drill volumes failed", "error", err)
	}
}

// docker runs one docker command with its output in out.
func (s *Service) docker(ctx context.Context, dir string, out io.Writer, args ...string) error {
	err := s.opts.Runner.Run(ctx, runner.Cmd{Name: "docker", Args: args, Dir: dir, CleanEnv: true, Stdout: out, Stderr: out})
	if err != nil {
		return fmt.Errorf("docker %s: %w", strings.Join(args[:min(len(args), 2)], " "), err)
	}
	return nil
}

// Recover settles what a restart of koroku interrupted. The drills that
// were running are recorded as failed before it returns. What they left on
// the host (the drill projects, volumes and scratch directories of this
// koroku's apps) is removed in the background: that asks Docker, which can
// take long to answer right after a boot, and nothing else of koroku's start
// waits for it. No drill starts until the removal is done (ErrBusy): it goes
// by name, and would take a new drill's project with it. The returned
// channel is closed when the removal is done.
//
// Drill projects of apps this koroku does not have are left alone: they
// belong to another koroku on the same Docker host.
func (s *Service) Recover(ctx context.Context) <-chan struct{} {
	drills, err := s.opts.Store.FailInterruptedRestoreDrills(ctx, s.opts.Clock.Now())
	if err != nil {
		s.opts.Logger.Error("recovering interrupted restore drills failed", "error", err)
	}
	done := make(chan struct{})
	s.mu.Lock()
	s.removing = done
	s.mu.Unlock()
	go func() {
		defer close(done)
		s.removeLeftovers(ctx, drills)
	}()
	return done
}

// removingLeftovers reports whether the removal Recover started is still
// going on.
func (s *Service) removingLeftovers() bool {
	s.mu.Lock()
	removing := s.removing
	s.mu.Unlock()
	if removing == nil {
		return false
	}
	select {
	case <-removing:
		return false
	default:
		return true
	}
}

func (s *Service) removeLeftovers(ctx context.Context, drills []store.RestoreDrill) {
	apps, err := s.opts.Store.ListApps(ctx)
	if err != nil {
		s.opts.Logger.Error("listing apps to clean up restore drills failed", "error", err)
	}
	slugs := map[int64]string{}
	own := map[string]bool{}
	for _, app := range apps {
		slugs[app.ID] = app.Slug
		own[app.Slug] = true
	}
	for _, d := range drills {
		s.opts.Logger.Warn("restore drill was interrupted by a restart", "drill", d.ID)
		if slug := slugs[d.AppID]; slug != "" {
			s.removeProject(ctx, slug, d.ID, "", nil)
		}
	}
	for _, name := range s.leftoverProjects(ctx) {
		if slug, id, ok := parseName(strings.TrimPrefix(name, projectPrefix)); ok && own[slug] {
			s.removeProject(ctx, slug, id, "", nil)
		}
	}
	s.removeVolumes(ctx, func(name string) bool {
		slug, _, ok := parseName(name)
		return ok && own[slug]
	})
	entries, err := os.ReadDir(s.opts.WorkDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		_ = os.RemoveAll(filepath.Join(s.opts.WorkDir, e.Name()))
	}
}

// leftoverProjects lists the Compose projects whose name starts with the
// drill prefix, running or not.
func (s *Service) leftoverProjects(ctx context.Context) []string {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var out bytes.Buffer
	if err := s.docker(ctx, "", &out, "compose", "ls", "--all", "--format", "json"); err != nil {
		s.opts.Logger.Error("listing Compose projects failed", "error", err)
		return nil
	}
	var projects []struct {
		Name string `json:"Name"`
	}
	if err := json.Unmarshal(out.Bytes(), &projects); err != nil {
		return nil
	}
	var names []string
	for _, p := range projects {
		if strings.HasPrefix(p.Name, projectPrefix) {
			names = append(names, p.Name)
		}
	}
	return names
}
