package deploy

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/tricknotes/koroku/internal/compose"
	"github.com/tricknotes/koroku/internal/runner"
	"github.com/tricknotes/koroku/internal/store"
)

// linkDocker plays the parts of docker that links use: networks, and
// containers by app and service with the networks they are on.
type linkDocker struct {
	mu sync.Mutex
	// networks maps a network to its label.
	networks map[string]string
	// containers maps "<slug>/<service>" to its networks, with the alias.
	containers map[string]map[string]string
	stopped    map[string]bool
	// events lists `up`s, connects and disconnects in order.
	events []string
	// fail makes a docker network command fail.
	fail func(args []string) error
}

func (d *linkDocker) handle(next func(context.Context, runner.Cmd) (string, error)) func(context.Context, runner.Cmd) (string, error) {
	return func(ctx context.Context, cmd runner.Cmd) (string, error) {
		if cmd.Name != "docker" {
			return next(ctx, cmd)
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		joined := strings.Join(cmd.Args, " ")
		switch cmd.Args[0] {
		case "compose":
			sub, _ := composeSubcommand(cmd.Args)
			slug := strings.TrimPrefix(cmd.Args[slices.Index(cmd.Args, "-p")+1], "koroku-")
			if sub == "up" {
				if slices.Contains(cmd.Args, "--no-start") {
					sub = "create"
				}
				d.events = append(d.events, sub+" "+slug)
				_, names := composeArgs(cmd.Args)
				if len(names) == 0 {
					names = []string{"db", "web"}
				}
				for _, service := range names {
					if d.containers[slug+"/"+service] == nil {
						d.containers[slug+"/"+service] = map[string]string{}
					}
				}
			}
			if sub == "rm" {
				_, names := composeArgs(cmd.Args)
				for _, service := range names {
					delete(d.containers, slug+"/"+service)
				}
			}
			return next(ctx, cmd)
		case "ps":
			var out []string
			for _, id := range slices.Sorted(maps.Keys(d.containers)) {
				slug, service, _ := strings.Cut(id, "/")
				on := slices.Sorted(maps.Keys(d.containers[id]))
				if _, network, ok := strings.Cut(joined, "network="); ok {
					if slices.Contains(on, network) {
						out = append(out, id)
					}
					continue
				}
				if !strings.Contains(joined, "project=koroku-"+slug+" ") {
					continue
				}
				if !strings.Contains(joined, "{{.Networks}}") {
					return next(ctx, cmd)
				}
				state := "running"
				if d.stopped[id] {
					state = "exited"
				}
				out = append(out, strings.Join([]string{id, "koroku-" + slug + "-" + service + "-1", service, state, strings.Join(append(on, "koroku-"+slug+"_default"), ",")}, "\t"))
			}
			return strings.Join(out, "\n"), nil
		case "network":
			if d.fail != nil {
				if err := d.fail(cmd.Args); err != nil {
					return "", err
				}
			}
			switch cmd.Args[1] {
			case "ls":
				var out []string
				for _, name := range slices.Sorted(maps.Keys(d.networks)) {
					line := name
					if strings.Contains(joined, "{{.Label") {
						line += "\t" + d.networks[name]
					}
					if _, label, ok := strings.Cut(joined, linkLabel+"="); !ok || strings.HasPrefix(label, d.networks[name]+" ") {
						out = append(out, line)
					}
				}
				return strings.Join(out, "\n"), nil
			case "create":
				if !slices.Contains(cmd.Args, "--internal") {
					return "", errors.New("the network is not internal")
				}
				_, label, _ := strings.Cut(cmd.Args[slices.Index(cmd.Args, "--label")+1], "=")
				d.networks[cmd.Args[len(cmd.Args)-1]] = label
			case "connect":
				network, id := cmd.Args[len(cmd.Args)-2], cmd.Args[len(cmd.Args)-1]
				if _, ok := d.networks[network]; !ok {
					return "", fmt.Errorf("no such network: %s", network)
				}
				alias := ""
				if i := slices.Index(cmd.Args, "--alias"); i > 0 {
					alias = cmd.Args[i+1]
				}
				d.containers[id][network] = alias
				d.events = append(d.events, "connect "+id)
			case "disconnect":
				delete(d.containers[cmd.Args[len(cmd.Args)-1]], cmd.Args[len(cmd.Args)-2])
				d.events = append(d.events, "disconnect "+cmd.Args[len(cmd.Args)-1])
			case "rm":
				for id, on := range d.containers {
					if _, ok := on[cmd.Args[2]]; ok {
						return "", fmt.Errorf("network has active endpoints: %s", id)
					}
				}
				delete(d.networks, cmd.Args[2])
			}
			return "", nil
		}
		return next(ctx, cmd)
	}
}

// on lists what is on a network as "<slug>/<service>[=alias]".
func (d *linkDocker) on(network string) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []string
	for _, id := range slices.Sorted(maps.Keys(d.containers)) {
		if alias, ok := d.containers[id][network]; ok {
			if alias != "" {
				id += "=" + alias
			}
			out = append(out, id)
		}
	}
	return out
}

func (d *linkDocker) takeEvents() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := d.events
	d.events = nil
	return out
}

func (d *linkDocker) set(fn func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	fn()
}

func fakeLinkDocker(h *harness) *linkDocker {
	d := &linkDocker{networks: map[string]string{}, containers: map[string]map[string]string{}, stopped: map[string]bool{}}
	h.runner.Handler = d.handle(h.handle)
	return d
}

const linkNet = "korokulink_blog_auth"

// linkFixture deploys the apps blog and sso.
func linkFixture(t *testing.T) (*harness, *linkDocker) {
	t.Helper()
	h := newHarness(t, nil)
	d := fakeLinkDocker(h)
	h.start()
	for _, slug := range []string{"blog", "sso"} {
		h.createApp(slug)
		if dep := h.deploy(slug, shaA); dep.Status != store.StatusSucceeded {
			t.Fatalf("deploy %s: %+v\n%s", slug, dep, h.log(slug, dep.ID))
		}
	}
	d.takeEvents()
	return h, d
}

func (h *harness) link(from, to, name string, services ...string) store.Link {
	h.t.Helper()
	l, err := h.engine.CreateLink(context.Background(), h.reload(from), h.reload(to), name, services)
	if err != nil {
		h.t.Fatalf("CreateLink: %v", err)
	}
	return l
}

func wantOn(t *testing.T, d *linkDocker, when string, want ...string) {
	t.Helper()
	if got := d.on(linkNet); !slices.Equal(got, want) {
		t.Errorf("%s: on the network = %v, want %v", when, got, want)
	}
}

func TestLinkIsMadeAndCutAtOnce(t *testing.T) {
	h, d := linkFixture(t)
	l := h.link("blog", "sso", "auth", "web")
	// Only the chosen service and the target's public service join.
	wantOn(t, d, "created", "blog/web", "sso/web=auth")
	if got := d.takeEvents(); slices.ContainsFunc(got, func(e string) bool { return !strings.HasPrefix(e, "connect ") }) {
		t.Errorf("creating the link did more than connect: %v", got)
	}
	if states := h.engine.LinkStates(context.Background(), []store.Link{l}); states[l.ID] != LinkConnected {
		t.Errorf("state = %v", states)
	}
	if _, err := h.engine.DeleteLink(context.Background(), h.reload("blog"), l.ID); err != nil {
		t.Fatal(err)
	}
	wantOn(t, d, "deleted")
	if len(d.networks) != 0 {
		t.Errorf("networks left = %v", d.networks)
	}
}

func TestLinkedAppAttachesBeforeItStarts(t *testing.T) {
	h, d := linkFixture(t)
	h.link("blog", "sso", "auth", "web")
	recreate := func(slug string) {
		d.set(func() { delete(d.containers, slug+"/web"); d.events = nil })
	}
	want := []string{"create blog", "connect blog/web", "up blog"}

	recreate("blog")
	first := h.deploy("blog", shaB)
	if first.Status != store.StatusSucceeded {
		t.Fatalf("deploy: %+v\n%s", first, h.log("blog", first.ID))
	}
	if got := d.takeEvents(); !slices.Equal(got, want) {
		t.Errorf("deploy: %v, want %v", got, want)
	}
	// The containers are created the way they are then started.
	var ups [][]string
	for _, c := range h.runner.Calls() {
		if sub, _ := composeSubcommand(c.Args); c.Name == "docker" && sub == "up" {
			ups = append(ups, c.Args[slices.Index(c.Args, "up"):])
		}
	}
	created, started := ups[len(ups)-2], ups[len(ups)-1]
	if !slices.Contains(started, "--wait") || slices.Contains(created, "--wait") || slices.Contains(created, "--wait-timeout") || slices.Contains(created, "-d") {
		t.Errorf("created with %v, started with %v", created, started)
	}
	if slices.Contains(started, "--remove-orphans") != slices.Contains(created, "--remove-orphans") {
		t.Errorf("created with %v, started with %v", created, started)
	}

	recreate("blog")
	if err := h.engine.Start(context.Background(), h.reload("blog")); err != nil {
		t.Fatal(err)
	}
	if got := d.takeEvents(); !slices.Equal(got, want) {
		t.Errorf("start: %v, want %v", got, want)
	}

	recreate("blog")
	if dep := h.rollback("blog", first.ID-2); dep.Status != store.StatusSucceeded {
		t.Fatalf("rollback: %+v\n%s", dep, h.log("blog", dep.ID))
	}
	if got := d.takeEvents(); !slices.Equal(got, want) {
		t.Errorf("rollback: %v, want %v", got, want)
	}

	// The target gets its name back too.
	recreate("sso")
	if dep := h.deploy("sso", shaB); dep.Status != store.StatusSucceeded {
		t.Fatalf("deploy the target: %+v", dep)
	}
	wantOn(t, d, "target deployed", "blog/web", "sso/web=auth")
}

func TestUnlinkedAppStartsInOneStep(t *testing.T) {
	h, d := linkFixture(t)
	if dep := h.deploy("blog", shaB); dep.Status != store.StatusSucceeded {
		t.Fatalf("deploy: %+v", dep)
	}
	if got := d.takeEvents(); !slices.Equal(got, []string{"up blog"}) {
		t.Errorf("events = %v", got)
	}
}

// A link is no condition for an app to run.
func TestDeployGoesOnWhenALinkCannotBeMade(t *testing.T) {
	h, d := linkFixture(t)
	h.link("blog", "sso", "auth", "web")
	d.set(func() {
		delete(d.containers, "blog/web")
		d.fail = func([]string) error { return errors.New("the daemon refused") }
	})
	dep := h.deploy("blog", shaB)
	if dep.Status != store.StatusSucceeded {
		t.Fatalf("deploy: %+v\n%s", dep, h.log("blog", dep.ID))
	}
	if log := h.log("blog", dep.ID); !strings.Contains(log, "the daemon refused") {
		t.Errorf("the log does not tell:\n%s", log)
	}
	wantOn(t, d, "refused", "sso/web=auth")
	d.set(func() { d.fail = nil })
	if err := h.engine.ReconcileLinks(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantOn(t, d, "reconciled", "blog/web", "sso/web=auth")
}

func TestReconcileLinksFollowsTheDatabase(t *testing.T) {
	h, d := linkFixture(t)
	ctx := context.Background()
	h.link("blog", "sso", "auth", "web")
	d.set(func() {
		// Docker lost the network, and someone attached the database.
		d.networks = map[string]string{
			"korokulink_blog_old":    "blog/old",
			"korokulink_elsewhere_x": "elsewhere/x",
		}
		d.containers["blog/web"] = map[string]string{"korokulink_blog_old": ""}
		d.containers["sso/web"] = map[string]string{}
	})
	if err := h.engine.ReconcileLinks(ctx); err != nil {
		t.Fatal(err)
	}
	wantOn(t, d, "lost network", "blog/web", "sso/web=auth")
	// The network of a deleted link goes; another koroku's stays.
	if got := slices.Sorted(maps.Keys(d.networks)); !slices.Equal(got, []string{linkNet, "korokulink_elsewhere_x"}) {
		t.Errorf("networks = %v", got)
	}

	d.set(func() { d.containers["sso/db"][linkNet] = "" })
	lock := h.engine.locks.get(h.reload("sso").ID)
	lock.Lock()
	if err := h.engine.ReconcileLinks(ctx); err != nil {
		t.Fatal(err)
	}
	wantOn(t, d, "while the target is busy", "blog/web", "sso/db", "sso/web=auth")
	lock.Unlock()
	if err := h.engine.ReconcileLinks(ctx); err != nil {
		t.Fatal(err)
	}
	wantOn(t, d, "stray container", "blog/web", "sso/web=auth")
}

func TestLinkRefusals(t *testing.T) {
	h, d := linkFixture(t)
	ctx := context.Background()
	blog, sso := h.reload("blog"), h.reload("sso")
	var refused *LinkRefusedError
	if _, err := h.engine.CreateLink(ctx, blog, sso, "db", []string{"web"}); !errors.As(err, &refused) || refused.Slug != "blog" {
		t.Errorf("the name of an own service: %v", err)
	}
	var missing *LinkServicesError
	if _, err := h.engine.CreateLink(ctx, blog, sso, "auth", []string{"web", "worker"}); !errors.As(err, &missing) || !slices.Equal(missing.Missing, []string{"worker"}) {
		t.Errorf("a service that is not there: %v", err)
	}
	if _, err := h.engine.CreateLink(ctx, blog, blog, "auth", []string{"web"}); !errors.Is(err, ErrLinkSelf) {
		t.Errorf("itself: %v", err)
	}
	// blog -> sso as "auth"; sso may not call a third app "auth", and
	// nobody may call blog "auth".
	h.createApp("third")
	h.link("blog", "sso", "auth", "web")
	if _, err := h.engine.CreateLink(ctx, sso, h.reload("third"), "auth", []string{"web"}); !errors.As(err, &refused) || refused.Slug != "sso" {
		t.Errorf("chained names, outgoing: %v", err)
	}
	if _, err := h.engine.CreateLink(ctx, h.reload("third"), blog, "auth", []string{"web"}); !errors.As(err, &refused) || refused.Slug != "blog" {
		t.Errorf("chained names, incoming: %v", err)
	}
	if links, _ := h.store.ListLinks(ctx); len(links) != 1 {
		t.Errorf("links = %v", links)
	}

	// A commit that takes the link's name is not started.
	h.mu.Lock()
	h.repoServices = strings.Replace(defaultRepoServices, `"db"`, `"auth"`, 1)
	h.mu.Unlock()
	d.takeEvents()
	dep := h.deploy("blog", shaB)
	if dep.Status != store.StatusFailed || !strings.Contains(h.log("blog", dep.ID), compose.RuleLinkName) {
		t.Errorf("deploy = %+v\n%s", dep, h.log("blog", dep.ID))
	}
	if got := d.takeEvents(); len(got) != 0 {
		t.Errorf("the refused deploy touched containers: %v", got)
	}
}

func TestDeletingAnAppRemovesItsLinks(t *testing.T) {
	h, d := linkFixture(t)
	h.link("blog", "sso", "auth", "web")
	if err := h.engine.Delete(context.Background(), h.reload("sso"), true); err != nil {
		t.Fatal(err)
	}
	if links, _ := h.store.ListLinks(context.Background()); len(links) != 0 || len(d.networks) != 0 {
		t.Errorf("links = %v, networks = %v", links, d.networks)
	}
	wantOn(t, d, "target deleted")
}

// The colours of a blue/green app: both call, one is called.
func TestLinksOfBlueGreenApps(t *testing.T) {
	b := newBGHarness(t, true)
	d := fakeLinkDocker(b.harness)
	ctx := context.Background()
	b.createApp("sso")
	b.deploy("blog", shaA)
	in, err := b.store.CreateLink(ctx, store.Link{AppID: b.reload("sso").ID, Name: "blog", TargetID: b.app.ID, Services: []string{"web"}}, b.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	out, err := b.store.CreateLink(ctx, store.Link{AppID: b.app.ID, Name: "auth", TargetID: b.reload("sso").ID, Services: []string{"web"}}, b.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := b.engine.ReconcileLinks(ctx); err != nil {
		t.Fatal(err)
	}
	if got := d.on(linkNetwork(in)); !slices.Equal(got, []string{"blog/web-blue=blog"}) {
		t.Errorf("called: %v", got)
	}
	d.takeEvents()

	// While the new colour starts and is checked it can call, but is not
	// called.
	var during [2][]string
	b.router.mu.Lock()
	b.router.onSync = func() {
		if during[0] == nil { // the first load is the switch
			during = [2][]string{d.on(linkNetwork(out)), d.on(linkNetwork(in))}
		}
	}
	b.router.mu.Unlock()
	if dep := b.deploy("blog", shaB); dep.Status != store.StatusSucceeded || dep.WebColor != store.ColorGreen {
		t.Fatalf("deploy = %+v\n%s", dep, b.log("blog", dep.ID))
	}
	if !slices.Equal(during[0], []string{"blog/web-blue", "blog/web-green"}) || !slices.Equal(during[1], []string{"blog/web-blue=blog"}) {
		t.Errorf("before the switch: calling %v, called %v", during[0], during[1])
	}
	events := d.takeEvents()
	if i := slices.Index(events, "connect blog/web-green"); i < 1 || events[i-1] != "create blog" || events[i+1] != "up blog" {
		t.Errorf("events = %v", events)
	}
	// The name follows the switch, not the start of the other services.
	switched := slices.Index(events[slices.Index(events, "up blog"):], "connect blog/web-green")
	others := slices.Index(events[slices.Index(events, "up blog"):], "create blog")
	if switched < 0 || others < switched {
		t.Errorf("the new colour is not called at the switch: %v", events)
	}
	if got := d.on(linkNetwork(in)); !slices.Equal(got, []string{"blog/web-green=blog"}) {
		t.Errorf("called after the drain: %v", got)
	}
}
