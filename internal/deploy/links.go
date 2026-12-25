package deploy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tricknotes/koroku/internal/compose"
	"github.com/tricknotes/koroku/internal/runner"
	"github.com/tricknotes/koroku/internal/store"
)

// Links between apps (ARCHITECTURE 6.4). Each link has a network of its
// own, and containers are attached to it with `docker network connect`, not
// through the override: a network joined through Compose also carries the
// bare service names, which would lead to the other app's service of the
// same name while the app's own is stopped.

// linkLabel marks the networks of links with "<calling slug>/<name>".
const linkLabel = "dev.koroku.link"

// linkReconcileInterval is how often the networks are compared with the
// database, like the periodic load of the proxy configuration.
const linkReconcileInterval = 5 * time.Minute

// linkOpTimeout bounds one round of docker network commands.
const linkOpTimeout = 2 * time.Minute

// ErrLinkSelf is returned for a link of an app to itself.
var ErrLinkSelf = errors.New("an app cannot be linked to itself")

// LinkRefusedError is returned when the releases that run cannot take part
// in a link. Slug is the app the findings are about.
type LinkRefusedError struct {
	Slug       string
	Violations []compose.Violation
}

func (e *LinkRefusedError) Error() string {
	parts := make([]string, len(e.Violations))
	for i, v := range e.Violations {
		parts[i] = v.String()
	}
	return "cannot link " + e.Slug + ": " + strings.Join(parts, "; ")
}

// LinkServicesError is returned when the calling app's running release does
// not have services chosen for a link.
type LinkServicesError struct{ Missing []string }

func (e *LinkServicesError) Error() string {
	return "the running release has no service " + strings.Join(e.Missing, ", ")
}

func linkNetwork(l store.Link) string { return compose.LinkNetwork(l.AppSlug, l.Name) }

// linkRoles is how app takes part in links.
func linkRoles(app store.App, links []store.Link) compose.LinkRoles {
	roles := compose.LinkRoles{WebService: app.WebService}
	for _, l := range links {
		if l.AppID == app.ID {
			roles.Calls = append(roles.Calls, compose.LinkCall{Name: l.Name, Services: l.Services})
		} else {
			roles.CalledAs = append(roles.CalledAs, l.Name)
		}
	}
	return roles
}

// checkLinks checks a release of the app against its links. With log, it
// also notes the services of links the release does not have: they are left
// out, so that a release from before the link can still run.
func (e *Engine) checkLinks(ctx context.Context, app store.App, project compose.Project, log *deployLog) error {
	links, err := e.opts.Store.ListLinksOf(ctx, app.ID)
	if err != nil {
		return err
	}
	if len(links) == 0 {
		return nil
	}
	roles := linkRoles(app, links)
	if found := compose.CheckLinks(project, roles); len(found) > 0 {
		if log != nil {
			for _, v := range found {
				log.Printf("Policy violation: %s", v)
			}
		}
		return &compose.PolicyError{Violations: found}
	}
	if log != nil {
		for _, call := range roles.Calls {
			for _, service := range call.Services {
				if _, ok := project.Services[service]; !ok {
					log.Printf("The link %q names the service %s, which this release does not have; it is left out.", call.Name, service)
				}
			}
		}
	}
	return nil
}

// linkAliases returns, for each of the app's link networks, the services
// that belong on it with their alias: the name of the link for the public
// service of the target (in its colour, ARCHITECTURE 7.2), "" for the
// services of the calling app.
func linkAliases(app store.App, links []store.Link) map[string]map[string]string {
	want := map[string]map[string]string{}
	for _, l := range links {
		services := map[string]string{}
		switch app.ID {
		case l.TargetID:
			services[app.LiveService(app.WebService)] = l.Name
		case l.AppID:
			for _, service := range l.Services {
				services[service] = ""
				if service == app.WebService {
					// Both colours call, also before the switch.
					for _, name := range compose.ColoredNames(service) {
						services[name] = ""
					}
				}
			}
		default:
			continue
		}
		want[linkNetwork(l)] = services
	}
	return want
}

// asReleased returns app with the public service of one of its releases,
// which differs from the setting until the next deploy.
func (e *Engine) asReleased(app store.App, release int64) store.App {
	if meta, err := e.readMeta(app.Slug, release); err == nil && meta.WebService != "" {
		app.WebService = meta.WebService
	}
	return app
}

// asDeployed is asReleased for the running release.
func (e *Engine) asDeployed(app store.App) store.App {
	if app.CurrentDeploymentID != nil {
		return e.asReleased(app, *app.CurrentDeploymentID)
	}
	return app
}

// linkedContainer is a container of an app with the networks it is on.
type linkedContainer struct {
	id, name, service string
	running           bool
	networks          []string
}

func (e *Engine) linkedContainers(ctx context.Context, app store.App) ([]linkedContainer, error) {
	out, err := runner.Output(ctx, e.opts.Runner, runner.Cmd{Name: "docker", Args: []string{
		"ps", "--all", "--no-trunc",
		"--filter", "label=com.docker.compose.project=" + app.ProjectName(),
		"--filter", "label=com.docker.compose.oneoff=False",
		"--format", "{{.ID}}\t{{.Names}}\t{{.Label \"com.docker.compose.service\"}}\t{{.State}}\t{{.Networks}}",
	}})
	if err != nil {
		return nil, fmt.Errorf("list the containers of %s: %w", app.Slug, err)
	}
	var containers []linkedContainer
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 5 {
			continue
		}
		containers = append(containers, linkedContainer{
			id: fields[0], name: fields[1], service: fields[2], running: fields[3] == "running",
			networks: strings.Split(fields[4], ","),
		})
	}
	return containers, nil
}

// ensureLinkNetwork makes the link's network when it does not exist. It is
// internal: it never becomes a way out of the host.
func (e *Engine) ensureLinkNetwork(ctx context.Context, l store.Link) error {
	network := linkNetwork(l)
	out, err := runner.Output(ctx, e.opts.Runner, runner.Cmd{Name: "docker", Args: []string{
		"network", "ls", "--filter", "label=" + linkLabel + "=" + l.AppSlug + "/" + l.Name, "--format", "{{.Name}}",
	}})
	if err != nil {
		return fmt.Errorf("list the link networks: %w", err)
	}
	if slices.Contains(strings.Fields(string(out)), network) {
		return nil
	}
	if _, err := runner.Output(ctx, e.opts.Runner, runner.Cmd{Name: "docker", Args: []string{
		"network", "create", "--internal", "--label", linkLabel + "=" + l.AppSlug + "/" + l.Name, network,
	}}); err != nil {
		return fmt.Errorf("create the network of the link %s: %w", l.Name, err)
	}
	return nil
}

// attachLinks makes the networks of the app's links and connects its
// containers that belong on them. It never disconnects: during a blue/green
// deploy the old colour stays reachable until it is removed.
func (e *Engine) attachLinks(ctx context.Context, app store.App, links []store.Link) error {
	var errs []error
	for _, l := range links {
		if err := e.ensureLinkNetwork(ctx, l); err != nil {
			errs = append(errs, err)
		}
	}
	containers, err := e.linkedContainers(ctx, app)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	want := linkAliases(app, links)
	for _, l := range links {
		network := linkNetwork(l)
		for _, c := range containers {
			alias, ok := want[network][c.service]
			if !ok || slices.Contains(c.networks, network) {
				continue
			}
			args := []string{"network", "connect"}
			if alias != "" {
				args = append(args, "--alias", alias)
			}
			_, err := runner.Output(ctx, e.opts.Runner, runner.Cmd{Name: "docker", Args: append(args, network, c.id)})
			// Another round may have connected it since the listing.
			if err != nil && !strings.Contains(err.Error(), "already exists") {
				errs = append(errs, fmt.Errorf("connect %s to the link %s: %w", c.name, l.Name, err))
			}
		}
	}
	return errors.Join(errs...)
}

// attachApp attaches the containers the app has now, by the app's row and
// links in the database and the public service of the release that runs (or
// starts). note receives a failure: a link is no condition for an app to
// run, and ReconcileLinks tries again.
func (e *Engine) attachApp(ctx context.Context, appID int64, webService string, note func(format string, args ...any)) {
	ctx, cancel := context.WithTimeout(ctx, linkOpTimeout)
	defer cancel()
	// A link deleted meanwhile must not get its network back.
	e.linkChanges.Lock()
	defer e.linkChanges.Unlock()
	app, err := e.opts.Store.GetAppByID(ctx, appID)
	if err == nil {
		app.WebService = webService
		var links []store.Link
		if links, err = e.opts.Store.ListLinksOf(ctx, appID); err == nil && len(links) > 0 {
			err = e.attachLinks(ctx, app, links)
		}
	}
	if err != nil {
		note("Connecting the links to other apps failed; koroku tries again within %s: %v", linkReconcileInterval, err)
	}
}

// linked wraps run so that each `up` of an app with links first creates the
// containers, then attaches them, then starts them: a service that calls
// the other app while it starts finds it. For an app without links nothing
// changes.
func (e *Engine) linked(app store.App, run composeRun, note func(format string, args ...any)) composeRun {
	return func(ctx context.Context, inv compose.Invocation, dir string, sub ...string) error {
		if sub[0] != "up" {
			return run(ctx, inv, dir, sub...)
		}
		links, err := e.opts.Store.ListLinksOf(ctx, app.ID)
		if err != nil {
			return err
		}
		if len(links) > 0 {
			if err := run(ctx, inv, dir, createOnly(sub)...); err != nil {
				return err
			}
			release, _ := strconv.ParseInt(filepath.Base(dir), 10, 64)
			e.attachApp(ctx, app.ID, e.asReleased(app, release).WebService, note)
		}
		return run(ctx, inv, dir, sub...)
	}
}

// createOnly turns the arguments of an `up` into the ones that create the
// same containers without starting them.
func createOnly(up []string) []string {
	out := []string{"up", "--no-start"}
	for i := 1; i < len(up); i++ {
		switch up[i] {
		case "--":
			return append(out, up[i:]...)
		case "-d", "--wait":
		case "--wait-timeout":
			i++
		default:
			out = append(out, up[i])
		}
	}
	return out
}

// logNote notes in the server log, for operations without a deploy log.
func (e *Engine) logNote(app store.App) func(format string, args ...any) {
	return func(format string, args ...any) {
		e.opts.Logger.Warn(fmt.Sprintf(format, args...), "app", app.Slug)
	}
}

// runningProject is the project of the app's running release; ok is false
// when the app has none.
func (e *Engine) runningProject(ctx context.Context, app store.App) (project compose.Project, ok bool, err error) {
	inv, dir, ok := e.currentInvocation(app)
	if !ok {
		return compose.Project{}, false, nil
	}
	project, err = e.composeConfigTo(ctx, inv, dir, io.Discard)
	return project, err == nil, err
}

// CreateLink links app to the public service of target under name, and
// attaches the containers of both that exist now.
func (e *Engine) CreateLink(ctx context.Context, app, target store.App, name string, services []string) (store.Link, error) {
	if app.ID == target.ID {
		return store.Link{}, ErrLinkSelf
	}
	ctx, cancel := context.WithTimeout(ctx, linkOpTimeout)
	defer cancel()
	// Links are checked against each other: one at a time.
	e.linkChanges.Lock()
	defer e.linkChanges.Unlock()
	link := store.Link{AppID: app.ID, AppSlug: app.Slug, Name: name, TargetID: target.ID, TargetSlug: target.Slug, Services: services}
	for _, end := range []store.App{e.asDeployed(app), e.asDeployed(target)} {
		links, err := e.opts.Store.ListLinksOf(ctx, end.ID)
		if err != nil {
			return store.Link{}, err
		}
		project, ok, err := e.runningProject(ctx, end)
		if err != nil {
			return store.Link{}, fmt.Errorf("read the running release of %s: %w", end.Slug, err)
		}
		if ok && end.ID == app.ID {
			var missing []string
			for _, service := range services {
				if _, found := project.Services[service]; !found || slices.Contains(compose.ColoredNames(end.WebService), service) {
					missing = append(missing, service)
				}
			}
			if len(missing) > 0 {
				return store.Link{}, &LinkServicesError{Missing: missing}
			}
		}
		// Without a release, only the names of the links are compared.
		if found := compose.CheckLinks(project, linkRoles(end, append(links, link))); len(found) > 0 {
			return store.Link{}, &LinkRefusedError{Slug: end.Slug, Violations: found}
		}
	}
	link, err := e.opts.Store.CreateLink(ctx, link, e.opts.Clock.Now())
	if err != nil {
		return store.Link{}, err
	}
	for _, end := range []store.App{e.asDeployed(target), e.asDeployed(app)} {
		if err := e.attachLinks(ctx, end, []store.Link{link}); err != nil {
			e.logNote(end)("Connecting a new link failed; koroku tries again within %s: %v", linkReconcileInterval, err)
		}
	}
	return link, nil
}

// LinkNotCutError is returned when a deleted link's network could not be
// removed: the apps may still reach each other until ReconcileLinks
// succeeds.
type LinkNotCutError struct{ Err error }

func (e *LinkNotCutError) Error() string { return "remove the link's network: " + e.Err.Error() }
func (e *LinkNotCutError) Unwrap() error { return e.Err }

// DeleteLink removes a link of app and cuts it at once.
func (e *Engine) DeleteLink(ctx context.Context, app store.App, id int64) (store.Link, error) {
	ctx, cancel := context.WithTimeout(ctx, linkOpTimeout)
	defer cancel()
	e.linkChanges.Lock()
	defer e.linkChanges.Unlock()
	link, err := e.opts.Store.GetLink(ctx, app.ID, id)
	if err != nil {
		return store.Link{}, err
	}
	if err := e.opts.Store.DeleteLink(ctx, app.ID, id); err != nil {
		return store.Link{}, err
	}
	if err := e.removeLinkNetwork(ctx, linkNetwork(link)); err != nil {
		return link, &LinkNotCutError{Err: err}
	}
	return link, nil
}

// removeLinkNetworks removes the networks of the links of a deleted app.
func (e *Engine) removeLinkNetworks(ctx context.Context, links []store.Link) {
	e.linkChanges.Lock()
	defer e.linkChanges.Unlock()
	for _, l := range links {
		if err := e.removeLinkNetwork(ctx, linkNetwork(l)); err != nil {
			e.opts.Logger.Warn("removing the network of a link failed", "network", linkNetwork(l), "error", err)
		}
	}
}

// networkContainers returns the IDs of the containers on a network,
// running or not.
func (e *Engine) networkContainers(ctx context.Context, network string) ([]string, error) {
	out, err := runner.Output(ctx, e.opts.Runner, runner.Cmd{Name: "docker", Args: []string{
		"ps", "--all", "--no-trunc", "--quiet", "--filter", "network=" + network,
	}})
	if err != nil {
		return nil, fmt.Errorf("list the containers on %s: %w", network, err)
	}
	return strings.Fields(string(out)), nil
}

func (e *Engine) disconnect(ctx context.Context, network, container string) error {
	_, err := runner.Output(ctx, e.opts.Runner, runner.Cmd{Name: "docker", Args: []string{
		"network", "disconnect", "--force", network, container,
	}})
	return err
}

func (e *Engine) removeLinkNetwork(ctx context.Context, network string) error {
	out, err := runner.Output(ctx, e.opts.Runner, runner.Cmd{Name: "docker", Args: []string{
		"network", "ls", "--filter", "label=" + linkLabel, "--format", "{{.Name}}",
	}})
	if err != nil {
		return fmt.Errorf("list the link networks: %w", err)
	}
	if !slices.Contains(strings.Fields(string(out)), network) {
		return nil
	}
	containers, err := e.networkContainers(ctx, network)
	if err != nil {
		return err
	}
	for _, id := range containers {
		if err := e.disconnect(ctx, network, id); err != nil {
			return fmt.Errorf("disconnect a container from %s: %w", network, err)
		}
	}
	if _, err := runner.Output(ctx, e.opts.Runner, runner.Cmd{Name: "docker", Args: []string{"network", "rm", network}}); err != nil {
		return fmt.Errorf("remove %s: %w", network, err)
	}
	return nil
}

// RunLinks keeps the networks as the database says, from koroku's start
// until ctx ends.
func (e *Engine) RunLinks(ctx context.Context) {
	ticker := time.NewTicker(linkReconcileInterval)
	defer ticker.Stop()
	for {
		if err := e.ReconcileLinks(ctx); err != nil && ctx.Err() == nil {
			e.opts.Logger.Warn("comparing the links between apps with docker failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// ReconcileLinks makes the missing networks and connections of the links
// in the database, and removes the ones it does not have. It heals what a
// container recreated by hand lost, and builds the networks on a restored
// host. Networks labelled for apps koroku does not know are left alone:
// they belong to another koroku on the same Docker.
func (e *Engine) ReconcileLinks(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, linkOpTimeout)
	defer cancel()
	// A link deleted half-way must not get its network back.
	e.linkChanges.Lock()
	defer e.linkChanges.Unlock()
	links, err := e.opts.Store.ListLinks(ctx)
	if err != nil {
		return err
	}
	apps, err := e.opts.Store.ListApps(ctx)
	if err != nil {
		return err
	}
	bySlug, byID := map[string]store.App{}, map[int64]store.App{}
	for _, app := range apps {
		bySlug[app.Slug], byID[app.ID] = app, app
	}

	var errs []error
	known := map[string]bool{}
	linksOf := map[int64][]store.Link{}
	for _, l := range links {
		known[linkNetwork(l)] = true
		linksOf[l.AppID] = append(linksOf[l.AppID], l)
		linksOf[l.TargetID] = append(linksOf[l.TargetID], l)
	}
	out, err := runner.Output(ctx, e.opts.Runner, runner.Cmd{Name: "docker", Args: []string{
		"network", "ls", "--filter", "label=" + linkLabel, "--format", `{{.Name}}` + "\t" + `{{.Label "` + linkLabel + `"}}`,
	}})
	if err != nil {
		return fmt.Errorf("list the link networks: %w", err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		network, label, _ := strings.Cut(line, "\t")
		slug, _, _ := strings.Cut(label, "/")
		if _, ours := bySlug[slug]; !ours || known[network] {
			continue
		}
		if err := e.removeLinkNetwork(ctx, network); err != nil {
			errs = append(errs, err)
		}
	}
	for _, app := range apps {
		if len(linksOf[app.ID]) > 0 {
			if err := e.attachLinks(ctx, e.asDeployed(app), linksOf[app.ID]); err != nil {
				errs = append(errs, err)
			}
		}
	}
	for _, l := range links {
		if err := e.pruneLink(ctx, l, byID[l.AppID], byID[l.TargetID]); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// pruneLink disconnects the containers that do not belong on the link's
// network. An app that is being deployed or operated on is left for the
// next round: the old colour of a blue/green deploy still answers.
func (e *Engine) pruneLink(ctx context.Context, l store.Link, ends ...store.App) error {
	network := linkNetwork(l)
	present, err := e.networkContainers(ctx, network)
	if err != nil {
		return err
	}
	belongs := map[string]bool{}
	for _, end := range ends {
		app := e.asDeployed(end)
		containers, err := e.linkedContainers(ctx, app)
		if err != nil {
			return err
		}
		services := linkAliases(app, []store.Link{l})[network]
		for _, c := range containers {
			if _, ok := services[c.service]; ok {
				belongs[c.id] = true
			}
		}
	}
	if !slices.ContainsFunc(present, func(id string) bool { return !belongs[id] }) {
		return nil
	}
	for _, end := range ends {
		lock := e.locks.get(end.ID)
		if !lock.TryLock() {
			return nil
		}
		defer lock.Unlock()
		// It may have changed before the lock was taken.
		if active, err := e.opts.Store.HasActiveDeployment(ctx, end.ID); err != nil || active {
			return err
		}
		if now, err := e.opts.Store.GetAppByID(ctx, end.ID); err != nil || now.WebColor != end.WebColor {
			return err
		}
	}
	var errs []error
	for _, id := range present {
		if !belongs[id] {
			if err := e.disconnect(ctx, network, id); err != nil {
				errs = append(errs, fmt.Errorf("disconnect a container from %s: %w", network, err))
			}
		}
	}
	return errors.Join(errs...)
}

// The states of a link.
const (
	// LinkConnected: running services on both ends are on the network.
	LinkConnected = "connected"
	// LinkTargetStopped, LinkCallerStopped: that end has no running
	// container to connect.
	LinkTargetStopped = "target_stopped"
	LinkCallerStopped = "caller_stopped"
	// LinkDisconnected: containers run but are not attached; the next
	// ReconcileLinks tries again.
	LinkDisconnected = "disconnected"
	// LinkUnknown: Docker did not answer.
	LinkUnknown = "unknown"
)

// LinkStates tells for each link, by ID, whether it works now.
func (e *Engine) LinkStates(ctx context.Context, links []store.Link) map[int64]string {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	type end struct {
		app        store.App
		containers []linkedContainer
		err        error
	}
	ends := map[int64]end{}
	load := func(id int64) end {
		if known, ok := ends[id]; ok {
			return known
		}
		var loaded end
		if loaded.app, loaded.err = e.opts.Store.GetAppByID(ctx, id); loaded.err == nil {
			loaded.app = e.asDeployed(loaded.app)
			loaded.containers, loaded.err = e.linkedContainers(ctx, loaded.app)
		}
		ends[id] = loaded
		return loaded
	}
	// attached counts the end's running containers that belong on the
	// network and the ones of them that are on it.
	attached := func(in end, l store.Link) (running, on int) {
		services := linkAliases(in.app, []store.Link{l})[linkNetwork(l)]
		for _, c := range in.containers {
			if _, ok := services[c.service]; ok && c.running {
				running++
				if slices.Contains(c.networks, linkNetwork(l)) {
					on++
				}
			}
		}
		return running, on
	}
	states := map[int64]string{}
	for _, l := range links {
		caller, target := load(l.AppID), load(l.TargetID)
		if caller.err != nil || target.err != nil {
			states[l.ID] = LinkUnknown
			continue
		}
		targets, targetsOn := attached(target, l)
		callers, callersOn := attached(caller, l)
		switch {
		case targets == 0:
			states[l.ID] = LinkTargetStopped
		case callers == 0:
			states[l.ID] = LinkCallerStopped
		case targetsOn < targets || callersOn < callers:
			states[l.ID] = LinkDisconnected
		default:
			states[l.ID] = LinkConnected
		}
	}
	return states
}
