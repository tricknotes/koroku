package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/tricknotes/koroku/internal/api"
	"github.com/tricknotes/koroku/internal/health"
)

// koroku tells systemd when it is ready and that it still works
// (ARCHITECTURE 10.11), with the datagrams of sd_notify(3). The protocol is
// a few lines of text on a unix socket, so it needs no library.

// notifier sends to systemd's notification socket. A nil *notifier (koroku
// not started by systemd, or by a unit that is not Type=notify) sends
// nothing.
type notifier struct {
	addr *net.UnixAddr
}

// newNotifier reads NOTIFY_SOCKET. A name starting with "@" is in the
// abstract namespace, which the net package handles by itself.
func newNotifier(getenv func(string) string) *notifier {
	path := getenv("NOTIFY_SOCKET")
	if path == "" {
		return nil
	}
	return &notifier{addr: &net.UnixAddr{Name: path, Net: "unixgram"}}
}

func (n *notifier) send(state string) error {
	if n == nil {
		return nil
	}
	conn, err := net.DialUnix("unixgram", nil, n.addr)
	if err != nil {
		return fmt.Errorf("notify systemd: %w", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Write([]byte(state)); err != nil {
		return fmt.Errorf("notify systemd: %w", err)
	}
	return nil
}

// watchdogInterval is the time systemd allows between two WATCHDOG=1, or 0
// when the unit has no watchdog or set it for another process.
func watchdogInterval(getenv func(string) string, pid int) time.Duration {
	usec, err := strconv.ParseInt(getenv("WATCHDOG_USEC"), 10, 64)
	if err != nil || usec <= 0 {
		return 0
	}
	if p := getenv("WATCHDOG_PID"); p != "" && p != strconv.Itoa(pid) {
		return 0
	}
	return time.Duration(usec) * time.Microsecond
}

// watchdogProbeTimeout bounds koroku's request to itself.
const watchdogProbeTimeout = 10 * time.Second

// selfCheck reports whether koroku can keep the watchdog quiet: its HTTP
// server answers, whatever the status, and no loop has stalled. A failing
// database alone does not count: a restart does not mend it
// (ARCHITECTURE 10.11).
type selfCheck struct {
	client      *http.Client
	url         string
	consoleHost string
	loops       *health.Monitor
}

func newSelfCheck(listenAddr, consoleHost string, loops *health.Monitor) *selfCheck {
	return &selfCheck{
		client: &http.Client{
			Timeout: watchdogProbeTimeout,
			// A connection of its own each time: a pooled one could answer
			// while the listener no longer accepts.
			Transport: &http.Transport{DisableKeepAlives: true, Proxy: nil},
		},
		url:         "http://" + listenAddr + api.HealthPath,
		consoleHost: consoleHost,
		loops:       loops,
	}
}

func (c *selfCheck) problem(ctx context.Context) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return err.Error()
	}
	// The console's host name is answered without a database lookup.
	req.Host = c.consoleHost
	res, err := c.client.Do(req)
	if err != nil {
		return "the HTTP server does not answer: " + err.Error()
	}
	_ = res.Body.Close()
	if stalled := c.loops.Stalled(); len(stalled) > 0 {
		return fmt.Sprintf("loops stopped going round: %v", stalled)
	}
	return ""
}

// runWatchdog sends WATCHDOG=1 at a third of the interval for as long as
// check finds no problem, until ctx is done. Once it finds one it stops
// sending, and systemd ends and restarts koroku when the interval runs out.
func runWatchdog(ctx context.Context, n *notifier, interval time.Duration, check func(context.Context) string, logger *slog.Logger) {
	if n == nil || interval <= 0 {
		return
	}
	ticker := time.NewTicker(interval / 3)
	defer ticker.Stop()
	failing := false
	for {
		switch problem := check(ctx); {
		case ctx.Err() != nil:
			return
		case problem != "":
			if !failing {
				logger.Error("koroku does not work: the systemd watchdog will restart it unless it recovers",
					"problem", problem, "within", interval)
			}
			failing = true
		default:
			if failing {
				logger.Info("koroku works again")
			}
			failing = false
			if err := n.send("WATCHDOG=1"); err != nil {
				logger.Warn("the systemd watchdog was not told", "error", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// notifyReady tells systemd that koroku accepts requests, and starts the
// watchdog when the unit has one.
func notifyReady(ctx context.Context, check *selfCheck, logger *slog.Logger) (stopping func()) {
	n := newNotifier(os.Getenv)
	if err := n.send("READY=1"); err != nil {
		logger.Warn("systemd was not told that koroku is ready", "error", err)
	}
	if interval := watchdogInterval(os.Getenv, os.Getpid()); n != nil && interval > 0 {
		go runWatchdog(ctx, n, interval, check.problem, logger)
	}
	return func() { _ = n.send("STOPPING=1") }
}
