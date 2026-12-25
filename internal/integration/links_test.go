//go:build integration

package integration

import (
	"fmt"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tricknotes/koroku/internal/compose"
)

// linkCaller is an app that calls "peer" while it starts, from a one-shot
// service, and has a database stand-in with an open port.
const linkCaller = `services:
  web:
    image: busybox:1.37
    command: ["sh", "-c", "mkdir -p /www && echo version=VERSION > /www/index.html && exec httpd -f -p 8080 -h /www"]
    stop_signal: SIGKILL
    ports: ["8080"]
    depends_on:
      boot:
        condition: service_completed_successfully
  boot:
    image: busybox:1.37
    command: ["sh", "-c", "wget -T 3 -qO- http://peer:8080/ || echo unreachable"]
    restart: "no"
  db:
    image: busybox:1.37
    command: ["sh", "-c", "mkdir -p /www && echo data > /www/index.html && exec httpd -f -p 5432 -h /www"]
    stop_signal: SIGKILL
`

// fetchFrom requests url inside a container; ok is false when it cannot.
func fetchFrom(container, url string) (body string, ok bool) {
	out, err := exec.Command("docker", "exec", container, "wget", "-T", "2", "-qO-", url).Output()
	return strings.TrimSpace(string(out)), err == nil
}

// addressOn is the address of a container on the network whose name has the
// suffix.
func addressOn(t *testing.T, container, suffix string) string {
	t.Helper()
	out, err := exec.Command("docker", "inspect", "--format",
		`{{range $name, $n := .NetworkSettings.Networks}}{{$name}}={{$n.IPAddress}}{{"\n"}}{{end}}`, container).Output()
	if err != nil {
		t.Fatalf("inspect %s: %v", container, err)
	}
	for _, line := range strings.Fields(string(out)) {
		if name, ip, _ := strings.Cut(line, "="); strings.HasSuffix(name, suffix) && ip != "" {
			return ip
		}
	}
	t.Fatalf("%s is on no network ending in %s: %s", container, suffix, out)
	return ""
}

func linkNetworks(t *testing.T, slug string) []string {
	t.Helper()
	out, err := exec.Command("docker", "network", "ls", "--filter", "name=^"+compose.LinkNetworkPrefix+slug+"_", "--format", "{{.Name}}").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(out))
}

// linkSlugs is slug for apps that are linked to each other. The networks of
// their links are removed after the containers of all of them.
func (e *env) linkSlugs(names ...string) []string {
	e.t.Helper()
	slugs := make([]string, len(names))
	e.t.Cleanup(func() {
		for _, slug := range slugs {
			for _, network := range linkNetworks(e.t, slug) {
				if out, err := exec.Command("docker", "network", "rm", network).CombinedOutput(); err != nil {
					e.t.Errorf("remove %s: %v %s", network, err, out)
				}
			}
		}
	})
	for i, name := range names {
		slugs[i] = e.slug(name)
	}
	return slugs
}

type linkList struct {
	Calls []struct {
		ID    int64  `json:"id"`
		URL   string `json:"url"`
		State string `json:"state"`
	} `json:"calls"`
}

func (e *env) link(from, to, name string, services ...string) (id int64) {
	e.t.Helper()
	var links linkList
	if status := e.call(http.MethodPost, "/api/apps/"+from+"/links", map[string]any{"name": name, "app": to, "services": services}, &links); status != http.StatusCreated {
		e.t.Fatalf("link %s to %s: status %d", from, to, status)
	}
	for _, l := range links.Calls {
		if l.URL == "http://"+name+":8080" {
			if l.State != "connected" {
				e.t.Errorf("link %s is %s", name, l.State)
			}
			return l.ID
		}
	}
	e.t.Fatalf("the new link is not listed: %+v", links)
	return 0
}

func (e *env) mustDeploy(slug string, body any) deployment {
	e.t.Helper()
	d := e.deploy(slug, body)
	if d.Status != "succeeded" {
		e.t.Fatalf("deploy %s %s: %s\n%s", slug, d.Status, d.Error, e.logText(d.ID))
	}
	return d
}

// Links between apps (ARCHITECTURE 6.4): one target called by a staging and
// a production app under the same name.
func TestLinks(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	targetRepo, callerRepo := newRepo(t, "build-app"), newRepo(t, "")
	targetSHA := targetRepo.commit("Target")
	callerRepo.write("compose.yaml", strings.Replace(linkCaller, "VERSION", "v1", 1))
	v1 := callerRepo.commit("Caller")
	slugs := e.linkSlugs("target", "staging", "prod")
	target, staging, prod := slugs[0], slugs[1], slugs[2]
	e.createApp(target, targetRepo.url())
	e.createApp(staging, callerRepo.url())
	e.createApp(prod, callerRepo.url())
	targetFirst := e.mustDeploy(target, map[string]string{"sha": targetSHA})
	beforeLink := e.mustDeploy(staging, map[string]string{"sha": v1})
	e.mustDeploy(prod, map[string]string{"sha": v1})
	container := func(slug, service string) string { return "koroku-" + slug + "-" + service + "-1" }
	reaches := func(when, slug string, want bool) {
		t.Helper()
		body, ok := fetchFrom(container(slug, "web"), "http://peer:8080/")
		if ok != want || (want && !strings.Contains(body, "version=")) {
			t.Errorf("%s: %s reaches the target = %v (%q), want %v", when, slug, ok, body, want)
		}
	}
	reaches("before the link", staging, false)

	// Both work at once, without recreating anything.
	started := map[string]string{}
	for _, slug := range []string{target, staging, prod} {
		started[slug] = containerStartedAt(t, "koroku-"+slug, "web")
	}
	// The proxy's protection is not on the way of a link.
	if status := e.call(http.MethodPatch, "/api/apps/"+target, map[string]any{"access_protection": true}, nil); status != http.StatusOK {
		t.Fatalf("protect the target: %d", status)
	}
	stagingLink := e.link(staging, target, "peer", "web", "boot")
	e.link(prod, target, "peer")
	reaches("linked", staging, true)
	reaches("linked", prod, true)
	for slug, at := range started {
		if now := containerStartedAt(t, "koroku-"+slug, "web"); now != at {
			t.Errorf("%s was restarted by the link", slug)
		}
	}

	// Nothing but the linked services is reachable, by name or address.
	stagingNet := compose.LinkNetwork(staging, "peer")
	callerDB := addressOn(t, container(staging, "db"), "_default")
	if body, ok := fetchFrom(container(staging, "web"), "http://db:5432/"); !ok || body != "data" {
		t.Fatalf("the caller does not reach its own db: %q", body)
	}
	for _, host := range []string{"db", container(staging, "db"), callerDB} {
		if body, ok := fetchFrom(container(target, "web"), "http://"+host+":5432/"); ok {
			t.Errorf("the target reaches the caller's db as %s: %q", host, body)
		}
	}
	for _, host := range []string{container(staging, "web"), addressOn(t, container(staging, "web"), "_default"), addressOn(t, container(staging, "web"), stagingNet)} {
		if body, ok := fetchFrom(container(prod, "web"), "http://"+host+":8080/"); ok {
			t.Errorf("the callers reach each other as %s: %q", host, body)
		}
	}
	if body, ok := fetchFrom(container(staging, "db"), "http://peer:8080/"); ok {
		t.Errorf("a service that was not chosen reaches the target: %q", body)
	}
	if out, err := exec.Command("docker", "exec", container(staging, "web"), "ping", "-c", "1", "-W", "2", "sidecar").CombinedOutput(); err == nil {
		t.Errorf("the caller reaches another service of the target:\n%s", out)
	}
	if out, err := exec.Command("docker", "network", "inspect", "--format", "{{.Internal}}", stagingNet).Output(); err != nil || strings.TrimSpace(string(out)) != "true" {
		t.Errorf("the network is not internal: %s %v", out, err)
	}

	// New containers find the target while they start.
	callerRepo.write("compose.yaml", strings.Replace(linkCaller, "VERSION", "v2", 1))
	v2 := callerRepo.commit("Caller v2")
	e.mustDeploy(staging, map[string]string{"sha": v2})
	exec.Command("docker", "rm", "-f", container(staging, "boot"), container(staging, "web")).Run() //nolint:errcheck
	e.mustDeploy(staging, map[string]string{"sha": v2})
	if out, err := exec.Command("docker", "logs", container(staging, "boot")).CombinedOutput(); err != nil || !strings.Contains(string(out), "version=") {
		t.Errorf("the one-shot service did not reach the target at its start: %s %v", out, err)
	}
	reaches("caller deployed", staging, true)

	targetRepo.write("VERSION", "t2\n")
	e.mustDeploy(target, map[string]string{"sha": targetRepo.commit("Target v2")})
	reaches("target deployed", staging, true)
	reaches("target deployed", prod, true)
	e.mustDeploy(target, map[string]any{"rollback_to": targetFirst.ID})
	reaches("target rolled back", staging, true)
	reaches("target rolled back", prod, true)

	// The caller does not depend on the target.
	if status := e.call(http.MethodPost, "/api/apps/"+target+"/stop", nil, nil); status != http.StatusOK {
		t.Fatalf("stop: %d", status)
	}
	reaches("target stopped", staging, false)
	e.mustDeploy(prod, map[string]string{"sha": v2})
	for _, op := range []string{target + "/start", staging + "/stop", staging + "/start"} {
		if status := e.call(http.MethodPost, "/api/apps/"+op, nil, nil); status != http.StatusOK {
			t.Fatalf("%s: %d", op, status)
		}
	}
	reaches("both started again", staging, true)
	reaches("target started again", prod, true)

	rollback := func() {
		t.Helper()
		e.mustDeploy(staging, map[string]any{"rollback_to": beforeLink.ID})
	}
	rollback()
	reaches("rolled back", staging, true)

	// Containers replaced behind koroku's back are attached again.
	if out, err := exec.Command("docker", "network", "disconnect", stagingNet, container(staging, "web")).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	reaches("disconnected by hand", staging, false)
	if err := e.engine.ReconcileLinks(t.Context()); err != nil {
		t.Error(err)
	}
	reaches("reconciled", staging, true)

	// Deleting cuts at once, and an older release does not bring it back.
	if status := e.call(http.MethodDelete, fmt.Sprintf("/api/apps/%s/links/%d", staging, stagingLink), nil, nil); status != http.StatusOK {
		t.Fatalf("delete the link: %d", status)
	}
	reaches("deleted", staging, false)
	reaches("the other caller's link deleted", prod, true)
	if left := linkNetworks(t, staging); len(left) != 0 {
		t.Errorf("networks left: %v", left)
	}
	e.mustDeploy(staging, map[string]string{"sha": v2})
	rollback()
	reaches("rolled back after the deletion", staging, false)

	// So does deleting the target app.
	if status := e.call(http.MethodDelete, "/api/apps/"+target+"?volumes=true", nil, nil); status >= 300 {
		t.Fatalf("delete the target: %d", status)
	}
	if left := linkNetworks(t, prod); len(left) != 0 {
		t.Errorf("networks left: %v", left)
	}
}

// A blue/green app at each end of a link.
func TestLinksOfBlueGreenApp(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	bgRepo, otherRepo := newRepo(t, "bluegreen-app"), newRepo(t, "")
	bgSHA := bgRepo.commit("Blue/green")
	otherRepo.write("compose.yaml", strings.Replace(linkCaller, "VERSION", "other", 1))
	otherSHA := otherRepo.commit("Other")
	slugs := e.linkSlugs("lbg", "lother")
	bg, other := slugs[0], slugs[1]
	e.createApp(bg, bgRepo.url())
	e.createApp(other, otherRepo.url())
	if status := e.call(http.MethodPatch, "/api/apps/"+bg, map[string]any{"blue_green": true, "blue_green_drain_seconds": 1}, nil); status != http.StatusOK {
		t.Fatalf("turn blue/green on: %d", status)
	}
	e.mustDeploy(bg, map[string]string{"sha": bgSHA})
	e.mustDeploy(other, map[string]string{"sha": otherSHA})
	e.link(other, bg, "shop")
	e.link(bg, other, "peer")

	from := "koroku-" + other + "-web-1"
	bgContainer := func() string {
		t.Helper()
		services := slices.DeleteFunc(runningServices(t, bg), func(s string) bool { return !strings.HasPrefix(s, "web-") })
		if len(services) != 1 {
			t.Fatalf("running copies = %v", services)
		}
		return "koroku-" + bg + "-" + services[0] + "-1"
	}
	check := func(when, version string) {
		t.Helper()
		if body, ok := fetchFrom(from, "http://shop:8080/"); !ok || !strings.Contains(body, "version="+version) {
			t.Errorf("%s: the blue/green app answers %q (%v), want version %s", when, body, ok, version)
		}
		if body, ok := fetchFrom(bgContainer(), "http://peer:8080/"); !ok || !strings.Contains(body, "version=other") {
			t.Errorf("%s: the blue/green app reaches %q (%v)", when, body, ok)
		}
	}
	first, err := fetchVersion(from, "http://shop:8080/")
	if err != nil {
		t.Fatal(err)
	}
	check("linked", first)
	blue := bgContainer()

	// Ask all through the next deployment.
	stop, done := make(chan struct{}), make(chan []string)
	go func() {
		var seen []string
		for {
			select {
			case <-stop:
				done <- seen
				return
			default:
				version, err := fetchVersion(from, "http://shop:8080/")
				if err != nil {
					version = "failed"
				}
				seen = append(seen, version)
				time.Sleep(50 * time.Millisecond)
			}
		}
	}()
	bgRepo.write("VERSION", "green\n")
	e.mustDeploy(bg, map[string]string{"sha": bgRepo.commit("Green")})
	close(stop)
	seen := <-done
	if green := bgContainer(); green == blue {
		t.Errorf("the deployment did not change the colour from %s", blue)
	}
	check("switched", "green")
	counts := map[string]int{}
	for _, v := range seen {
		counts[v]++
	}
	t.Logf("answers over the link during the switch: %v", counts)
	// The name leads to the old colour until it is stopped, and nothing
	// repeats a request that meets that moment.
	if counts[first] == 0 || counts["green"] == 0 || counts["failed"]*10 > len(seen) {
		t.Errorf("answers over the link during the switch: %v", counts)
	}

	// A release that does not start leaves the link with the old colour.
	bgRepo.write("VERSION", "broken\n")
	if d := e.deploy(bg, map[string]string{"sha": bgRepo.commit("Broken")}); d.Status != "failed" {
		t.Errorf("the broken release is %s", d.Status)
	}
	check("after a failed deployment", "green")
}

func fetchVersion(container, url string) (string, error) {
	body, ok := fetchFrom(container, url)
	if !ok {
		return "", fmt.Errorf("%s does not answer in %s", url, container)
	}
	for _, line := range strings.Split(body, "\n") {
		if v, found := strings.CutPrefix(line, "version="); found {
			return v, nil
		}
	}
	return "", fmt.Errorf("no version in %q", body)
}
