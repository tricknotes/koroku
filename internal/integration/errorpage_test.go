//go:build integration

package integration

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"testing"
	"time"

	"github.com/tricknotes/koroku/internal/caddy"
	"github.com/tricknotes/koroku/internal/errorpage"
)

// TestErrorPagesThroughCaddy runs a real Caddy with the generated
// configuration and checks what visitors get for an app that is stopped or
// does not answer, and that an error the app sends itself passes unchanged
// (ARCHITECTURE 8.5). It runs the oldest Caddy koroku supports, too.
func TestErrorPagesThroughCaddy(t *testing.T) {
	t.Parallel()
	for name, image := range map[string]string{"oldest": "caddy:2.8.4", "current": "caddy:2"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testErrorPages(t, image)
		})
	}
}

func testErrorPages(t *testing.T, image string) {
	if err := exec.Command("docker", "image", "inspect", image).Run(); err != nil {
		if out, err := exec.Command("docker", "pull", "--quiet", image).CombinedOutput(); err != nil {
			t.Skipf("the %s image is not available: %v: %s", image, err, out)
		}
	}
	const (
		stoppedHost = "paused.dev.example.com"
		deadHost    = "dead.dev.example.com"
		gateHost    = "gate.dev.example.com"
		aliveHost   = "alive.dev.example.com"
		logDir      = "/tmp/koroku-access"
	)
	alivePort := serveOn(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, "the app's own error")
	}))
	config, err := caddy.Generate(caddy.Input{
		ConsoleHost:     "console.dev.example.com",
		ConsoleUpstream: fmt.Sprintf("127.0.0.1:%d", freePort(t)), // koroku is down
		ListenIP:        "127.0.0.1",
		InternalCA:      true,
		AccessLogDir:    logDir,
		Apps: []caddy.App{
			{Slug: "paused", HostPort: freePort(t), Hostnames: []string{stoppedHost}, Stopped: true, NoIndex: true},
			{Slug: "dead", HostPort: freePort(t), Hostnames: []string{deadHost}, NoIndex: true},
			{Slug: "gate", HostPort: freePort(t), Hostnames: []string{gateHost}, Protected: true},
			{Slug: "alive", HostPort: alivePort, Hostnames: []string{aliveHost}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Give up on a dead upstream sooner than koroku lets Caddy.
	config = bytes.ReplaceAll(config, []byte(`"try_duration": "30s"`), []byte(`"try_duration": "1s"`))
	config = bytes.ReplaceAll(config, []byte(`"try_duration": "10s"`), []byte(`"try_duration": "1s"`))
	httpsPort, caddyLog := startCaddy(t, image, "errorpage", config)

	client := &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, fmt.Sprintf("127.0.0.1:%d", httpsPort))
			},
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // Caddy's local CA
		},
	}
	const browser = "text/html,application/xhtml+xml,*/*;q=0.8"
	for _, c := range []struct {
		name, method, host, accept string
		status                     int
		contentType, body          string
		robots                     string
	}{
		{"stopped, browser", http.MethodGet, stoppedHost, browser, 503, "text/html; charset=utf-8", errorpage.Stopped.HTML(), "noindex"},
		{"stopped, client", http.MethodGet, stoppedHost, "application/json", 503, "text/plain; charset=utf-8", "the app is stopped\n", "noindex"},
		{"dead, browser", http.MethodGet, deadHost, browser, 502, "text/html; charset=utf-8", errorpage.NotResponding.HTML(), "noindex"},
		{"dead, form", http.MethodPost, deadHost, browser, 502, "text/html; charset=utf-8", errorpage.NotResponding.HTML(), "noindex"},
		{"dead, HEAD", http.MethodHead, deadHost, browser, 502, "text/html; charset=utf-8", "", "noindex"},
		{"dead, client", http.MethodGet, deadHost, "*/*", 502, "text/plain; charset=utf-8", "the app is not responding\n", "noindex"},
		{"gate without koroku", http.MethodGet, gateHost, browser, 502, "text/html; charset=utf-8", errorpage.NotResponding.HTML(), ""},
		{"the app's own 502", http.MethodGet, aliveHost, browser, 502, "text/plain; charset=utf-8", "the app's own error", ""},
		{"the console", http.MethodGet, "console.dev.example.com", browser, 502, "", "", ""},
	} {
		req, err := http.NewRequest(c.method, "https://"+c.host+"/page", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Accept", c.accept)
		res, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s: %v\n--- caddy ---\n%s", c.name, err, caddyLog.String())
		}
		body, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if res.StatusCode != c.status || string(body) != c.body ||
			res.Header.Get("Content-Type") != c.contentType || res.Header.Get("X-Robots-Tag") != c.robots {
			t.Errorf("%s: %d %v\n%s", c.name, res.StatusCode, res.Header, body)
		}
		if ours := c.body != "" && c.host != aliveHost; ours && res.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: the page may be cached: %v", c.name, res.Header)
		}
	}

	// The reason is in the access log of the app.
	container := fmt.Sprintf("koroku-errorpage-test-%d", httpsPort)
	for slug, want := range map[string]string{
		"dead":   "connection refused",
		"paused": "the app is stopped or was never deployed",
		"alive":  "",
	} {
		out, err := exec.Command("docker", "exec", container, "head", "-n", "1", logDir+"/"+slug+".log").Output()
		if err != nil {
			t.Fatalf("access log of %s: %v", slug, err)
		}
		var entry struct {
			Status int    `json:"status"`
			Error  string `json:"error"`
		}
		if err := json.Unmarshal(out, &entry); err != nil {
			t.Fatalf("access log of %s: %v: %s", slug, err, out)
		}
		if entry.Status < 500 || (want == "") != (entry.Error == "") || !bytes.Contains([]byte(entry.Error), []byte(want)) {
			t.Errorf("access log of %s: %s, want the error %q", slug, out, want)
		}
	}
}
