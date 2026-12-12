package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	hostfiles "github.com/tricknotes/koroku/deploy"
	"github.com/tricknotes/koroku/internal/config"
	"github.com/tricknotes/koroku/internal/drain"
	"github.com/tricknotes/koroku/internal/runner"
)

// errDrainCanceled is returned when the operator stops koroku drain or
// koroku upgrade while it waits; koroku takes new work again.
var errDrainCanceled = errors.New("canceled while waiting: koroku takes new work again")

// checkConfig is "koroku check-config": it loads config.toml and nothing
// else. koroku upgrade runs it with the new binary before it changes
// anything, as an unknown key keeps koroku from starting.
func checkConfig(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("check-config", flag.ContinueOnError)
	flags.SetOutput(stderr)
	configPath := flags.String("config", config.DefaultPath, "path to config.toml")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if _, err := config.Load(*configPath); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "%s can be read\n", *configPath)
	return nil
}

// drainCommand is "koroku drain": the running koroku starts no new work
// and the command returns once the work in progress is over. koroku stays
// drained until it restarts or the drain is canceled (ARCHITECTURE 10.10).
func drainCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("drain", flag.ContinueOnError)
	flags.SetOutput(stderr)
	configPath := flags.String("config", config.DefaultPath, "path to config.toml")
	cancel := flags.Bool("cancel", false, "cancel the drain: koroku takes new work again")
	if err := flags.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	api := newControlClient(controlSocketPath(cfg.DataDir))
	if *cancel {
		if _, err := api.Resume(ctx); err != nil {
			return fmt.Errorf("cancel the drain: %w", controlHint(err))
		}
		fmt.Fprintln(stdout, "koroku takes new work again.")
		return nil
	}
	if err := drainAndWait(ctx, api, stdout, 5*time.Second); err != nil {
		if errors.Is(err, errDrainCanceled) {
			// 130, as for a command ended by Ctrl-C: provision.sh then does
			// not restart koroku.
			fmt.Fprintln(stderr, "koroku:", err)
			return exitStatus(130)
		}
		return err
	}
	fmt.Fprintln(stdout, "Nothing is running. koroku starts no new work until it restarts; \"koroku drain -cancel\" takes it back.")
	return nil
}

// controlHint adds what an unreachable control socket usually means.
func controlHint(err error) error {
	return fmt.Errorf("%w (is koroku running, and a version with the control socket?)", err)
}

// drainAndWait drains the running koroku and waits until no work is left,
// listing it whenever it changes. When ctx ends first, the drain is
// canceled.
func drainAndWait(ctx context.Context, api controlAPI, out io.Writer, interval time.Duration) error {
	st, err := api.Drain(ctx)
	if err != nil {
		return fmt.Errorf("ask koroku to drain: %w", controlHint(err))
	}
	fmt.Fprintln(out, "koroku starts no new work from now on; queued deployments wait for the restart.")
	last := ""
	for len(st.Active) > 0 {
		if listed := describeWork(st.Active, time.Now()); listed != last {
			fmt.Fprintf(out, "Waiting for the work in progress to finish (Ctrl-C cancels):\n%s", listed)
			last = listed
		}
		select {
		case <-ctx.Done():
			return resumeAfterCancel(api)
		case <-time.After(interval):
		}
		st, err = api.Status(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return resumeAfterCancel(api)
			}
			return fmt.Errorf("read the work in progress: %w", err)
		}
	}
	return nil
}

func resumeAfterCancel(api controlAPI) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := api.Resume(ctx); err != nil {
		return fmt.Errorf("canceled while waiting, and canceling the drain failed: %w; run \"koroku drain -cancel\"", err)
	}
	return errDrainCanceled
}

// describeWork lists the work, one line each, with the minutes since it
// started. Only the names count when the list is compared for a change.
func describeWork(work []drain.Work, now time.Time) string {
	var b strings.Builder
	for _, w := range work {
		fmt.Fprintf(&b, "  - %s (started %s ago)\n", w.What, now.Sub(w.Since).Truncate(time.Minute))
	}
	return b.String()
}

// upgradeCommand is "koroku upgrade" (ARCHITECTURE 10.10): the new
// version is a published release (-latest, -version) or a binary at hand.
func upgradeCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("upgrade", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		fmt.Fprintln(stderr, "Usage: koroku upgrade [flags] (-latest | -version <tag> | <new koroku binary>)")
		flags.PrintDefaults()
	}
	configPath := flags.String("config", config.DefaultPath, "path to config.toml")
	target := flags.String("target", "/usr/local/bin/koroku", "the installed binary to replace")
	unit := flags.String("unit", "koroku", "the systemd unit that runs koroku")
	noDrain := flags.Bool("no-drain", false, "restart without waiting for the work in progress (for a running koroku without the control socket)")
	latest := flags.Bool("latest", false, "upgrade to the latest published release")
	tag := flags.String("version", "", "upgrade to the release of this tag (like v0.2.0)")
	repo := flags.String("repo", defaultReleaseRepo, "the GitHub repository the releases come from")
	if err := flags.Parse(args); err != nil {
		return err
	}
	given := flags.NArg()
	if *latest {
		given++
	}
	if *tag != "" {
		given++
	}
	if given != 1 || flags.NArg() > 1 {
		flags.Usage()
		return errors.New("give one of -latest, -version <tag> or the path of a new koroku binary")
	}
	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	u := &upgrader{
		runner:     runner.Exec{},
		api:        newControlClient(controlSocketPath(cfg.DataDir)),
		out:        stdout,
		configPath: *configPath,
		target:     *target,
		unit:       *unit,
		root:       "/",
		interval:   5 * time.Second,
		waitUp:     60 * time.Second,
		noDrain:    *noDrain,
	}
	if flags.NArg() == 1 {
		return u.run(ctx, flags.Arg(0))
	}
	src, err := newReleaseSource(*repo)
	if err != nil {
		return err
	}
	return u.runRelease(ctx, src, *tag, cfg.DataDir)
}

// runRelease downloads a release (the latest when tag is empty) into a
// directory under dataDir and upgrades to its binary.
func (u *upgrader) runRelease(ctx context.Context, src *releaseSource, tag, dataDir string) error {
	if tag == "" {
		latest, err := src.latestTag(ctx)
		if err != nil {
			return err
		}
		tag = latest
		fmt.Fprintf(u.out, "The latest release of %s is %s.\n", src.repo, tag)
	}
	if running := u.runningVersion(ctx); running == tag {
		fmt.Fprintf(u.out, "koroku %s is running already; nothing to do.\n", tag)
		return nil
	}
	dir, err := os.MkdirTemp(dataDir, "upgrade-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	binary, err := src.fetch(ctx, tag, dir, u.out)
	if err != nil {
		return err
	}
	return u.run(ctx, binary)
}

// runningVersion is the version of the running koroku, or of the
// installed binary when koroku does not answer.
func (u *upgrader) runningVersion(ctx context.Context) string {
	if !u.noDrain {
		if st, err := u.api.Status(ctx); err == nil {
			return st.Version
		}
	}
	if out, err := runner.Output(ctx, u.runner, runner.Cmd{Name: u.target, Args: []string{"version"}}); err == nil {
		return strings.TrimSpace(string(out))
	}
	return ""
}

// upgrader replaces the installed binary once the running koroku is
// drained, restarts it and waits for the new version to answer.
type upgrader struct {
	runner     runner.Runner
	api        controlAPI
	out        io.Writer
	configPath string
	target     string
	unit       string
	// root is the directory the host files go under: "/" but in tests.
	root string
	// interval is how often the work in progress is read; waitUp how long
	// the new koroku has to answer after the restart.
	interval, waitUp time.Duration
	// noDrain restarts at once: the running koroku may predate the
	// control socket.
	noDrain bool
}

func (u *upgrader) run(ctx context.Context, binary string) error {
	binary, err := filepath.Abs(binary)
	if err != nil {
		return err
	}
	// 1. The new binary runs here and reads the configuration.
	out, err := runner.Output(ctx, u.runner, runner.Cmd{Name: binary, Args: []string{"version"}})
	if err != nil {
		return fmt.Errorf("%s does not run on this host: %w", binary, err)
	}
	newVersion := strings.TrimSpace(string(out))
	if _, err := runner.Output(ctx, u.runner, runner.Cmd{Name: binary, Args: []string{"check-config", "-config", u.configPath}}); err != nil {
		return fmt.Errorf("koroku %s cannot read %s: %w; compare it with deploy/config.example.toml of that version", newVersion, u.configPath, err)
	}
	var before controlStatus
	if u.noDrain {
		fmt.Fprintf(u.out, "Upgrading koroku to %s without waiting for the work in progress.\n", newVersion)
	} else {
		if before, err = u.api.Status(ctx); err != nil {
			return fmt.Errorf("reach the running koroku: %w; a koroku without the control socket is upgraded with -no-drain", controlHint(err))
		}
		fmt.Fprintf(u.out, "Upgrading koroku %s to %s.\n", before.Version, newVersion)
		// 2. Nothing is interrupted by the restart.
		if err := drainAndWait(ctx, u.api, u.out, u.interval); err != nil {
			return err
		}
	}

	// 3. The unit and the Caddy files of the new version.
	if err := u.installHostFiles(ctx, binary); err != nil {
		_ = resumeAfterCancel(u.api)
		return fmt.Errorf("%w; koroku takes new work again", err)
	}

	// 4. The running process keeps its file; the new one takes the name.
	prev := filepath.Join(filepath.Dir(u.target), filepath.Base(u.target)+".prev")
	if err := copyFileAtomic(u.target, prev, 0o755); err != nil {
		_ = resumeAfterCancel(u.api)
		return fmt.Errorf("keep the current binary as %s: %w; koroku takes new work again", prev, err)
	}
	if err := copyFileAtomic(binary, u.target, 0o755); err != nil {
		_ = resumeAfterCancel(u.api)
		return fmt.Errorf("install %s: %w; koroku takes new work again", u.target, err)
	}
	fmt.Fprintf(u.out, "Installed %s (the previous one is %s).\n", u.target, prev)

	// 5. Restart and wait for the new process to answer.
	if err := u.runner.Run(ctx, runner.Cmd{Name: "systemctl", Args: []string{"restart", u.unit}, Stdout: u.out, Stderr: u.out}); err != nil {
		return u.failed(prev, fmt.Errorf("systemctl restart %s: %w", u.unit, err))
	}
	deadline := time.Now().Add(u.waitUp)
	for {
		st, err := u.api.Status(ctx)
		if err == nil && (before.PID == 0 || st.PID != before.PID) && st.Version == newVersion {
			fmt.Fprintf(u.out, "koroku %s is running.\n", st.Version)
			return nil
		}
		if time.Now().After(deadline) {
			if err == nil {
				err = fmt.Errorf("it answers as %s (process %d)", st.Version, st.PID)
			}
			return u.failed(prev, fmt.Errorf("the new koroku did not answer within %s: %w", u.waitUp, err))
		}
		select {
		case <-ctx.Done():
			return u.failed(prev, ctx.Err())
		case <-time.After(time.Second):
		}
	}
}

// installHostFiles lets the new binary write the files it embeds, and
// restarts Caddy when its drop-in changed: a drop-in applies only to a new
// process.
func (u *upgrader) installHostFiles(ctx context.Context, binary string) error {
	dropIn := filepath.Join(u.root, hostfiles.CaddyDropIn)
	before, _ := os.ReadFile(dropIn)
	if err := u.runner.Run(ctx, runner.Cmd{Name: binary, Args: []string{"install-host-files", "-root", u.root}, Stdout: u.out, Stderr: u.out}); err != nil {
		return fmt.Errorf("install the host files of the new version: %w", err)
	}
	after, _ := os.ReadFile(dropIn)
	if bytes.Equal(before, after) {
		return nil
	}
	fmt.Fprintln(u.out, "The Caddy drop-in changed; restarting Caddy (open connections are closed once).")
	if err := u.runner.Run(ctx, runner.Cmd{Name: "systemctl", Args: []string{"try-restart", "caddy"}, Stdout: u.out, Stderr: u.out}); err != nil {
		return fmt.Errorf("systemctl try-restart caddy: %w", err)
	}
	return nil
}

// failed says how to look into a restart that went wrong and how to go
// back. It does not go back on its own: the new version may have migrated
// the database already, which the previous one may not run on.
func (u *upgrader) failed(prev string, err error) error {
	back := fmt.Sprintf("cp -p %s %s && systemctl restart %s", prev, u.target, u.unit)
	// The previous version puts its own unit and Caddy files back, when
	// it knows how.
	if help, herr := runner.Output(context.Background(), u.runner, runner.Cmd{Name: prev, Args: []string{"help"}}); herr == nil && strings.Contains(string(help), "install-host-files") {
		back = prev + " install-host-files && " + back
	}
	fmt.Fprintf(u.out, `
The new koroku is not up. Look at the reason with:
  journalctl -u %[1]s -n 50 --no-pager
To go back to the previous binary (if the new one has not changed the database yet):
  %[2]s
`, u.unit, back)
	return err
}

// copyFileAtomic copies src to dst through a temporary file in dst's
// directory, so that dst is either the old file or the whole new one.
func copyFileAtomic(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	tmp, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dst)
}
