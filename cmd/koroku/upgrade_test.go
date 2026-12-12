package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	hostfiles "github.com/tricknotes/koroku/deploy"
	"github.com/tricknotes/koroku/internal/drain"
	"github.com/tricknotes/koroku/internal/runner"
)

// The control socket drains the gate, lists the work in progress and
// resumes, for root only.
func TestControlSocket(t *testing.T) {
	dir := t.TempDir()
	path := controlSocketPath(dir)
	// A file left behind by a koroku that did not stop cleanly.
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := listenControl(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode = %v, %v", info.Mode(), err)
	}
	gate := &drain.Gate{}
	notified := 0
	srv := &http.Server{Handler: controlHandler(gate, func() { notified++ }, "1.2.3", slog.New(slog.DiscardHandler)), ReadHeaderTimeout: time.Second}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })

	ctx := context.Background()
	api := newControlClient(path)
	done := gate.Hold("blog: deployment #7")
	st, err := api.Drain(ctx)
	if err != nil || !st.Draining || st.Version != "1.2.3" || st.PID != os.Getpid() || len(st.Active) != 1 || st.Active[0].What != "blog: deployment #7" {
		t.Fatalf("drain = %+v, %v", st, err)
	}
	if _, err := gate.Begin("blog: task"); !errors.Is(err, drain.ErrDraining) {
		t.Fatalf("new work while drained: %v", err)
	}
	done()
	if st, err = api.Status(ctx); err != nil || len(st.Active) != 0 {
		t.Fatalf("status = %+v, %v", st, err)
	}
	if st, err = api.Resume(ctx); err != nil || st.Draining || notified != 1 {
		t.Fatalf("resume = %+v, %v (notified %d)", st, err, notified)
	}
}

// fakeControl stands in for the running koroku: its work ends after a
// number of status reads, and a restart (through the runner) brings up
// another process with another version.
type fakeControl struct {
	mu       sync.Mutex
	version  string
	pid      int
	draining bool
	reads    int // status reads before the work is over
	calls    []string
}

func (f *fakeControl) status() controlStatus {
	st := controlStatus{Version: f.version, PID: f.pid, Draining: f.draining, Active: []drain.Work{}}
	if f.reads > 0 {
		st.Active = []drain.Work{{What: "blog: deployment #7", Since: time.Now()}}
	}
	return st
}

func (f *fakeControl) Status(context.Context) (controlStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "status")
	st := f.status()
	if f.reads > 0 {
		f.reads--
	}
	return st, nil
}

func (f *fakeControl) Drain(context.Context) (controlStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "drain")
	f.draining = true
	return f.status(), nil
}

func (f *fakeControl) Resume(context.Context) (controlStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "resume")
	f.draining = false
	return f.status(), nil
}

func (f *fakeControl) restarted(version string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "restart")
	f.version, f.pid, f.draining = version, f.pid+1, false
}

func newUpgradeFixture(t *testing.T, work int) (*upgrader, *fakeControl, *runner.Fake, *bytes.Buffer, string) {
	t.Helper()
	dir := t.TempDir()
	target := filepath.Join(dir, "koroku")
	if err := os.WriteFile(target, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	newBinary := filepath.Join(dir, "koroku.new")
	if err := os.WriteFile(newBinary, []byte("new binary"), 0o700); err != nil {
		t.Fatal(err)
	}
	ctl := &fakeControl{version: "0.9.0", pid: 100, reads: work}
	run := &runner.Fake{}
	run.Handler = func(_ context.Context, cmd runner.Cmd) (string, error) {
		switch {
		case cmd.Name == newBinary && cmd.Args[0] == "version":
			return "1.0.0\n", nil
		case cmd.Name == newBinary && cmd.Args[0] == "check-config":
			return "", nil
		case cmd.Name == newBinary && cmd.Args[0] == "install-host-files":
			// What the new binary does, with this runner for systemctl.
			_, err := installHostFiles(context.Background(), &runner.Fake{}, cmd.Args[2], io.Discard)
			return "", err
		case cmd.Name == "systemctl" && cmd.Args[0] == "restart":
			ctl.restarted("1.0.0")
			return "", nil
		case cmd.Name == "systemctl":
			return "", nil
		case strings.HasSuffix(cmd.Name, ".prev") && cmd.Args[0] == "help":
			return usage, nil
		}
		return "", errors.New("unexpected command " + cmd.String())
	}
	var out bytes.Buffer
	u := &upgrader{
		runner: run, api: ctl, out: &out, configPath: "/etc/koroku/config.toml",
		target: target, unit: "koroku", root: filepath.Join(dir, "root"),
		interval: time.Millisecond, waitUp: 5 * time.Second,
	}
	return u, ctl, run, &out, newBinary
}

// koroku upgrade waits for the work in progress, keeps the previous binary,
// installs the new one, restarts koroku and waits for the new version.
func TestUpgrade(t *testing.T) {
	u, ctl, run, out, newBinary := newUpgradeFixture(t, 3)
	if err := u.run(context.Background(), newBinary); err != nil {
		t.Fatalf("upgrade: %v\n%s", err, out)
	}
	if got, _ := os.ReadFile(u.target); string(got) != "new binary" {
		t.Errorf("target = %q", got)
	}
	if info, _ := os.Stat(u.target); info.Mode().Perm() != 0o755 {
		t.Errorf("target mode = %v", info.Mode())
	}
	if got, _ := os.ReadFile(u.target + ".prev"); string(got) != "old binary" {
		t.Errorf("prev = %q", got)
	}
	// The restart comes after the work was over.
	calls := strings.Join(ctl.calls, " ")
	if !strings.HasPrefix(calls, "status drain status status status restart status") {
		t.Errorf("calls = %s", calls)
	}
	for _, want := range []string{"Upgrading koroku 0.9.0 to 1.0.0.", "blog: deployment #7", "koroku 1.0.0 is running."} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	// The host files of the new version are in place before the restart;
	// on a first install the Caddy drop-in is new, so Caddy restarts.
	var cmds []string
	for _, c := range run.Calls() {
		cmds = append(cmds, strings.TrimSpace(filepath.Base(c.Name)+" "+strings.Join(c.Args[:min(2, len(c.Args))], " ")))
	}
	if got, want := strings.Join(cmds, ", "), "koroku.new version, koroku.new check-config -config, koroku.new install-host-files -root, systemctl try-restart caddy, systemctl restart koroku"; got != want {
		t.Errorf("commands = %s\nwant %s", got, want)
	}
	for _, f := range hostfiles.HostFiles {
		want, _ := f.Content()
		if got, err := os.ReadFile(filepath.Join(u.root, f.Path)); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s not installed: %v", f.Path, err)
		}
	}
}

// A binary that cannot read the configuration changes nothing.
func TestUpgradeRefusesABinaryThatCannotReadTheConfig(t *testing.T) {
	u, ctl, run, _, newBinary := newUpgradeFixture(t, 0)
	run.Handler = func(_ context.Context, cmd runner.Cmd) (string, error) {
		if cmd.Args[0] == "version" {
			return "1.0.0\n", nil
		}
		return "", errors.New("unknown key [foo]")
	}
	err := u.run(context.Background(), newBinary)
	if err == nil || !strings.Contains(err.Error(), "cannot read") {
		t.Fatalf("err = %v", err)
	}
	if len(ctl.calls) != 0 {
		t.Errorf("the running koroku was asked %v", ctl.calls)
	}
	if got, _ := os.ReadFile(u.target); string(got) != "old binary" {
		t.Errorf("target = %q", got)
	}
}

// Ctrl-C while waiting cancels the drain and installs nothing.
func TestUpgradeCanceledWhileWaiting(t *testing.T) {
	u, ctl, _, _, newBinary := newUpgradeFixture(t, 1_000_000)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	if err := u.run(ctx, newBinary); !errors.Is(err, errDrainCanceled) {
		t.Fatalf("err = %v", err)
	}
	ctl.mu.Lock()
	draining := ctl.draining
	ctl.mu.Unlock()
	if draining {
		t.Error("still draining after the cancel")
	}
	if got, _ := os.ReadFile(u.target); string(got) != "old binary" {
		t.Errorf("target = %q", got)
	}
}

// A new koroku that does not come up is reported with the way back.
func TestUpgradeReportsANewKorokuThatDoesNotAnswer(t *testing.T) {
	u, _, run, out, newBinary := newUpgradeFixture(t, 0)
	u.waitUp = 50 * time.Millisecond
	handler := run.Handler
	run.Handler = func(ctx context.Context, cmd runner.Cmd) (string, error) {
		if cmd.Name == "systemctl" {
			return "", nil // the same process keeps answering
		}
		return handler(ctx, cmd)
	}
	if err := u.run(context.Background(), newBinary); err == nil {
		t.Fatal("no error")
	}
	if !strings.Contains(out.String(), u.target+".prev install-host-files && cp -p "+u.target+".prev "+u.target) {
		t.Errorf("output lacks the way back:\n%s", out)
	}
}

// koroku drain reaches a running serve through the control socket, returns
// once nothing runs, and -cancel takes the drain back.
func TestDrainCommandAgainstServe(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.toml")
	configText := fmt.Sprintf("base_domain = \"dev.example.com\"\nlisten = \"127.0.0.1:0\"\ndata_dir = %q\nmaster_key_file = %q\n[caddy]\nenabled = false\n",
		filepath.Join(dir, "data"), filepath.Join(dir, "master.key"))
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- serve(ctx, []string{"--config", configPath}, io.Discard, ready) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("serve exited early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not become ready")
	}
	t.Cleanup(func() {
		cancel()
		<-done
	})

	var out bytes.Buffer
	if err := run(context.Background(), []string{"drain", "-config", configPath}, &out, io.Discard); err != nil {
		t.Fatalf("drain: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "Nothing is running.") {
		t.Errorf("drain output:\n%s", out.String())
	}
	api := newControlClient(controlSocketPath(filepath.Join(dir, "data")))
	if st, err := api.Status(context.Background()); err != nil || !st.Draining {
		t.Fatalf("status after drain = %+v, %v", st, err)
	}
	out.Reset()
	if err := run(context.Background(), []string{"drain", "-config", configPath, "-cancel"}, &out, io.Discard); err != nil {
		t.Fatalf("drain -cancel: %v", err)
	}
	if st, err := api.Status(context.Background()); err != nil || st.Draining {
		t.Fatalf("status after cancel = %+v, %v", st, err)
	}
	if err := run(context.Background(), []string{"check-config", "-config", configPath}, io.Discard, io.Discard); err != nil {
		t.Errorf("check-config: %v", err)
	}
}

// -no-drain upgrades a koroku that predates the control socket: nothing is
// asked of it before the restart.
func TestUpgradeWithoutDrain(t *testing.T) {
	u, ctl, _, out, newBinary := newUpgradeFixture(t, 3)
	u.noDrain = true
	if err := u.run(context.Background(), newBinary); err != nil {
		t.Fatalf("upgrade: %v\n%s", err, out)
	}
	if calls := strings.Join(ctl.calls, " "); !strings.HasPrefix(calls, "restart status") {
		t.Errorf("calls = %s", calls)
	}
}

// A second upgrade with the same host files leaves Caddy alone.
func TestUpgradeKeepsCaddyWhenItsDropInIsTheSame(t *testing.T) {
	u, _, run, out, newBinary := newUpgradeFixture(t, 0)
	if _, err := installHostFiles(context.Background(), &runner.Fake{}, u.root, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := u.run(context.Background(), newBinary); err != nil {
		t.Fatalf("upgrade: %v\n%s", err, out)
	}
	for _, c := range run.Calls() {
		if c.Name == "systemctl" && c.Args[0] == "try-restart" {
			t.Errorf("Caddy restarted: %v", c)
		}
	}
}
