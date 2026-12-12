package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tricknotes/koroku/internal/clock"
	"github.com/tricknotes/koroku/internal/health"
)

// listenNotify stands in for systemd's notification socket.
func listenNotify(t *testing.T) (*net.UnixConn, func(string) string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "notify")
	conn, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn, func(key string) string {
		if key == "NOTIFY_SOCKET" {
			return path
		}
		return ""
	}
}

func receive(t *testing.T, conn *net.UnixConn, wait time.Duration) (string, bool) {
	t.Helper()
	buf := make([]byte, 256)
	_ = conn.SetReadDeadline(time.Now().Add(wait))
	n, err := conn.Read(buf)
	if err != nil {
		return "", false
	}
	return string(buf[:n]), true
}

func TestNotifierSends(t *testing.T) {
	conn, getenv := listenNotify(t)
	n := newNotifier(getenv)
	if err := n.send("READY=1"); err != nil {
		t.Fatal(err)
	}
	if got, ok := receive(t, conn, time.Second); !ok || got != "READY=1" {
		t.Fatalf("received %q, %v", got, ok)
	}
}

func TestNotifierWithoutSystemd(t *testing.T) {
	n := newNotifier(func(string) string { return "" })
	if n != nil {
		t.Fatalf("notifier = %+v, want nil", n)
	}
	if err := n.send("READY=1"); err != nil {
		t.Fatal(err)
	}
}

func TestWatchdogInterval(t *testing.T) {
	env := map[string]string{}
	getenv := func(k string) string { return env[k] }
	if got := watchdogInterval(getenv, 42); got != 0 {
		t.Errorf("no watchdog: %v", got)
	}
	env["WATCHDOG_USEC"] = "120000000"
	if got := watchdogInterval(getenv, 42); got != 2*time.Minute {
		t.Errorf("interval = %v", got)
	}
	env["WATCHDOG_PID"] = "42"
	if got := watchdogInterval(getenv, 42); got != 2*time.Minute {
		t.Errorf("for this process: %v", got)
	}
	env["WATCHDOG_PID"] = "7"
	if got := watchdogInterval(getenv, 42); got != 0 {
		t.Errorf("for another process: %v", got)
	}
}

func TestWatchdogStopsWhileFailing(t *testing.T) {
	conn, getenv := listenNotify(t)
	var problem atomic.Value
	problem.Store("")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		runWatchdog(ctx, newNotifier(getenv), 30*time.Millisecond,
			func(context.Context) string { return problem.Load().(string) },
			slog.New(slog.DiscardHandler))
	}()
	defer func() { cancel(); <-done }()

	if got, ok := receive(t, conn, time.Second); !ok || got != "WATCHDOG=1" {
		t.Fatalf("healthy: received %q, %v", got, ok)
	}
	problem.Store("stuck")
	// Drain what was sent before the problem was seen, then expect silence.
	for {
		if _, ok := receive(t, conn, 50*time.Millisecond); !ok {
			break
		}
	}
	if got, ok := receive(t, conn, 100*time.Millisecond); ok {
		t.Fatalf("while failing: received %q", got)
	}
	problem.Store("")
	if got, ok := receive(t, conn, time.Second); !ok || got != "WATCHDOG=1" {
		t.Fatalf("recovered: received %q, %v", got, ok)
	}
}

func TestSelfCheck(t *testing.T) {
	var host atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host.Store(r.Host)
		// The answer's status does not matter: a failing database alone is
		// not a reason to restart.
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `{"status":"unhealthy","failing":["db"]}`)
	}))
	defer srv.Close()
	clk := clock.NewFake(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	monitor := &health.Monitor{Clock: clk}
	monitor.Loop("deploy", 15*time.Second)
	check := newSelfCheck(strings.TrimPrefix(srv.URL, "http://"), "console.dev.example.com", monitor)

	if got := check.problem(context.Background()); got != "" {
		t.Fatalf("problem = %q, want none", got)
	}
	if got := host.Load(); got != "console.dev.example.com" {
		t.Errorf("Host = %v", got)
	}

	clk.Advance(time.Hour)
	if got := check.problem(context.Background()); !strings.Contains(got, "deploy") {
		t.Errorf("stalled loop: problem = %q", got)
	}

	srv.Close()
	if got := check.problem(context.Background()); !strings.Contains(got, "does not answer") {
		t.Errorf("server gone: problem = %q", got)
	}
}

// TestServeTalksToSystemd runs koroku serve under a stand-in for systemd: it
// says READY=1 once it listens, keeps sending WATCHDOG=1, answers
// GET /healthz and says STOPPING=1 when it stops.
func TestServeTalksToSystemd(t *testing.T) {
	conn, getenv := listenNotify(t)
	t.Setenv("NOTIFY_SOCKET", getenv("NOTIFY_SOCKET"))
	t.Setenv("WATCHDOG_USEC", "300000")
	t.Setenv("WATCHDOG_PID", "")

	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.toml")
	configText := fmt.Sprintf("base_domain = \"dev.example.com\"\nlisten = \"127.0.0.1:0\"\ndata_dir = %q\nmaster_key_file = %q\n[caddy]\nenabled = false\n",
		filepath.Join(dir, "data"), filepath.Join(dir, "etc", "master.key"))
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, []string{"--config", configPath, "--insecure-no-auth"}, io.Discard, ready)
	}()
	var addr string
	select {
	case addr = <-ready:
	case err := <-done:
		t.Fatalf("serve exited early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not become ready")
	}

	if got, ok := receive(t, conn, 5*time.Second); !ok || got != "READY=1" {
		t.Fatalf("first message %q, %v; want READY=1", got, ok)
	}
	for range 2 {
		if got, ok := receive(t, conn, 5*time.Second); !ok || got != "WATCHDOG=1" {
			t.Fatalf("received %q, %v; want WATCHDOG=1", got, ok)
		}
	}

	resp, err := http.Get("http://" + addr + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"status":"ok"`) {
		t.Fatalf("GET /healthz: %d %s", resp.StatusCode, body)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve returned %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("serve did not shut down")
	}
	for {
		got, ok := receive(t, conn, time.Second)
		if !ok {
			t.Fatal("no STOPPING=1")
		}
		if got == "STOPPING=1" {
			break
		}
	}
}
