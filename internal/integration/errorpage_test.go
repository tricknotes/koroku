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

func needImage(t *testing.T, image string) {
	t.Helper()
	if err := exec.Command("docker", "image", "inspect", image).Run(); err != nil {
		if out, err := exec.Command("docker", "pull", "--quiet", image).CombinedOutput(); err != nil {
			t.Skipf("the %s image is not available: %v: %s", image, err, out)
		}
	}
}

func shortenRetries(config []byte) []byte {
	config = bytes.ReplaceAll(config, []byte(`"try_duration": "30s"`), []byte(`"try_duration": "1s"`))
	return bytes.ReplaceAll(config, []byte(`"try_duration": "10s"`), []byte(`"try_duration": "1s"`))
}

// clientFor sends every request to the Caddy on the port.
func clientFor(httpsPort int) *http.Client {
	return &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, fmt.Sprintf("127.0.0.1:%d", httpsPort))
			},
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // Caddy's local CA
		},
	}
}

func testErrorPages(t *testing.T, image string) {
	needImage(t, image)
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
	config = shortenRetries(config)
	httpsPort, caddyLog := startCaddy(t, image, "errorpage", config)

	client := clientFor(httpsPort)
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

// TestAppErrorPagesThroughCaddy registers pages of apps while a real Caddy
// runs: they are used, changed and taken away without a new configuration
// (ARCHITECTURE 8.5).
func TestAppErrorPagesThroughCaddy(t *testing.T) {
	t.Parallel()
	for name, image := range map[string]string{"oldest": "caddy:2.8.4", "current": "caddy:2"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testAppErrorPages(t, image)
		})
	}
}

func testAppErrorPages(t *testing.T, image string) {
	needImage(t, image)
	const (
		pagesDir = "/tmp/koroku-error-pages"
		browser  = "text/html,application/xhtml+xml,*/*;q=0.8"
		deadPage = "<h1>dead {env.PATH} {http.request.uri}</h1>"
		stopPage = "<h1>paused</h1>"
	)
	alivePort := serveOn(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, "the app's own error")
	}))
	config, err := caddy.Generate(caddy.Input{
		ConsoleHost:     "console.dev.example.com",
		ConsoleUpstream: fmt.Sprintf("127.0.0.1:%d", freePort(t)),
		ListenIP:        "127.0.0.1",
		InternalCA:      true,
		ErrorPagesDir:   pagesDir,
		Apps: []caddy.App{
			{Slug: "paused", HostPort: freePort(t), Hostnames: []string{"paused.dev.example.com"}, Stopped: true, NoIndex: true},
			{Slug: "dead", HostPort: freePort(t), Hostnames: []string{"dead.dev.example.com", "www.example.org"}},
			{Slug: "plain", HostPort: freePort(t), Hostnames: []string{"plain.dev.example.com"}},
			{Slug: "alive", HostPort: alivePort, Hostnames: []string{"alive.dev.example.com"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	httpsPort, caddyLog := startCaddy(t, image, "apperrorpage", shortenRetries(config))
	client := clientFor(httpsPort)
	container := fmt.Sprintf("koroku-apperrorpage-test-%d", httpsPort)

	local := t.TempDir()
	publish := func(pages map[string]string) {
		t.Helper()
		if err := errorpage.WriteDir(local, pages); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("docker", "exec", container, "rm", "-rf", pagesDir).CombinedOutput(); err != nil {
			t.Fatalf("rm: %v: %s", err, out)
		}
		if out, err := exec.Command("docker", "cp", local, container+":"+pagesDir).CombinedOutput(); err != nil {
			t.Fatalf("docker cp: %v: %s", err, out)
		}
	}
	check := func(name, method, host string, header map[string]string, status int, want string) http.Header {
		t.Helper()
		req, err := http.NewRequest(method, "https://"+host+"/some/page?q=1", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Accept", browser)
		for k, v := range header {
			req.Header.Set(k, v)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s: %v\n--- caddy ---\n%s", name, err, caddyLog.String())
		}
		defer func() { _ = res.Body.Close() }()
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != status || string(body) != want {
			t.Errorf("%s: %d %v\n%s", name, res.StatusCode, res.Header, body)
		}
		return res.Header
	}

	const dead, paused = "dead.dev.example.com", "paused.dev.example.com"
	// No directory yet.
	check("before", http.MethodGet, dead, nil, 502, errorpage.NotResponding.HTML())

	publish(map[string]string{"dead": deadPage, "paused": stopPage, "alive": "<h1>unused</h1>"})
	h := check("dead", http.MethodGet, dead, nil, 502, deadPage)
	for name, want := range map[string]string{
		"Content-Type": "text/html; charset=utf-8", "Cache-Control": "no-store", "X-Content-Type-Options": "nosniff",
		"Etag": "", "Last-Modified": "", "Accept-Ranges": "",
	} {
		if h.Get(name) != want {
			t.Errorf("%s = %q, want %q", name, h.Get(name), want)
		}
	}
	check("custom domain", http.MethodGet, "www.example.org", nil, 502, deadPage)
	check("form", http.MethodPost, dead, nil, 502, deadPage)
	check("HEAD", http.MethodHead, dead, nil, 502, "")
	check("range", http.MethodGet, dead, map[string]string{"Range": "bytes=0-3"}, 502, deadPage)
	check("conditional", http.MethodGet, dead, map[string]string{"If-Modified-Since": time.Now().Add(time.Hour).UTC().Format(http.TimeFormat), "If-None-Match": "*"}, 502, deadPage)
	check("precondition", http.MethodGet, dead, map[string]string{"If-Match": `"x"`}, 502, deadPage)
	check("client", http.MethodGet, dead, map[string]string{"Accept": "application/json"}, 502, "the app is not responding\n")
	if h := check("stopped", http.MethodGet, paused, nil, 503, stopPage); h.Get("X-Robots-Tag") != "noindex" {
		t.Errorf("stopped: X-Robots-Tag = %q", h.Get("X-Robots-Tag"))
	}
	check("another app", http.MethodGet, "plain.dev.example.com", nil, 502, errorpage.NotResponding.HTML())
	check("the app's own 502", http.MethodGet, "alive.dev.example.com", nil, 502, "the app's own error")

	publish(map[string]string{"dead": "<h1>changed</h1>"})
	check("changed", http.MethodGet, dead, nil, 502, "<h1>changed</h1>")
	check("removed", http.MethodGet, paused, nil, 503, errorpage.Stopped.HTML())
}
