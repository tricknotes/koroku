// Package routing keeps the reverse proxy in line with the database: it
// builds the Caddy configuration from apps and domains, loads it, and
// verifies custom domains.
package routing

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/tricknotes/koroku/internal/caddy"
	"github.com/tricknotes/koroku/internal/errorpage"
	"github.com/tricknotes/koroku/internal/store"
)

// Settings are the configuration values that shape the proxy config.
type Settings struct {
	BaseDomain      string
	ConsoleHost     string
	ConsoleUpstream string
	AdminListen     string
	ACMECA          string
	ACMEEmail       string
	AccessLogDir    string
	ErrorPagesDir   string
	ListenIP        string
	InternalCA      bool
}

// Router regenerates the whole Caddy configuration from the database and
// loads it. It never applies partial updates.
type Router struct {
	Store    *store.Store
	Loader   caddy.Loader
	Settings Settings
	Logger   *slog.Logger

	mu     sync.Mutex
	loaded bool
	last   [sha256.Size]byte

	pagesMu sync.Mutex

	statusMu     sync.Mutex
	lastLoadedAt *time.Time
	lastError    string
}

// Status describes the last attempt to load the configuration into Caddy.
type Status struct {
	// LastLoadedAt is when a load last succeeded; nil if none has yet.
	LastLoadedAt *time.Time
	// LastError explains the most recent attempt if it failed.
	LastError string
}

// Status reports the outcome of the most recent sync.
func (r *Router) Status() Status {
	r.statusMu.Lock()
	defer r.statusMu.Unlock()
	return Status{LastLoadedAt: r.lastLoadedAt, LastError: r.lastError}
}

func (r *Router) recordResult(err error) {
	r.statusMu.Lock()
	defer r.statusMu.Unlock()
	if err != nil {
		r.lastError = err.Error()
		return
	}
	now := time.Now().UTC()
	r.lastLoadedAt, r.lastError = &now, ""
}

// recordPagesError keeps the error of the pages in the status next to a
// configuration that is loaded, and drops it once they are written.
func (r *Router) recordPagesError(err error) {
	r.statusMu.Lock()
	defer r.statusMu.Unlock()
	r.lastError = ""
	if err != nil {
		r.lastError = err.Error()
	}
}

// Build renders the Caddy configuration for the current database content.
func (r *Router) Build(ctx context.Context) ([]byte, error) {
	apps, err := r.Store.ListApps(ctx)
	if err != nil {
		return nil, err
	}
	active, err := r.Store.ListActiveDomains(ctx)
	if err != nil {
		return nil, err
	}
	byApp := map[int64][]store.Domain{}
	for _, d := range active {
		byApp[d.AppID] = append(byApp[d.AppID], d)
	}

	in := caddy.Input{
		ConsoleHost:     r.Settings.ConsoleHost,
		ConsoleUpstream: r.Settings.ConsoleUpstream,
		AdminListen:     r.Settings.AdminListen,
		ACMECA:          r.Settings.ACMECA,
		ACMEEmail:       r.Settings.ACMEEmail,
		AccessLogDir:    r.Settings.AccessLogDir,
		ErrorPagesDir:   r.Settings.ErrorPagesDir,
		ListenIP:        r.Settings.ListenIP,
		InternalCA:      r.Settings.InternalCA,
	}
	for _, app := range apps {
		route := caddy.App{
			Slug:      app.Slug,
			HostPort:  app.LivePort(),
			Hostnames: []string{DefaultHostname(app.Slug, r.Settings.BaseDomain)},
			// An app that was never deployed has nothing to proxy to; it
			// gets the same fixed 503 page as a stopped one.
			Stopped: app.DesiredState != store.DesiredRunning || app.CurrentDeploymentID == nil,
			// koroku answers for a sleeping app and wakes it (ARCHITECTURE 8.4).
			Sleeping:    app.SleepingSince != nil,
			Protected:   app.AccessProtection,
			ExemptPaths: app.ProtectionExemptPaths,
			// Staging apps stay out of search engines even when public
			// (ARCHITECTURE 8.3).
			NoIndex: app.Environment == store.EnvironmentStaging,
		}
		for _, d := range byApp[app.ID] {
			route.Hostnames = append(route.Hostnames, d.Hostname)
			if d.IsPrimary {
				route.Primary = d.Hostname
			}
		}
		in.Apps = append(in.Apps, route)
	}
	config, err := caddy.Generate(in)
	if err != nil {
		return nil, fmt.Errorf("generate caddy config: %w", err)
	}
	return config, nil
}

// DefaultHostname is the automatically assigned hostname of an app.
func DefaultHostname(slug, baseDomain string) string { return slug + "." + baseDomain }

// Sync loads the configuration when it differs from the last one loaded by
// this process. Ordinary redeploys therefore do not reload the proxy.
func (r *Router) Sync(ctx context.Context) error { return r.sync(ctx, false) }

// SyncErrorPages makes the files with the error pages of the apps match the
// database (ARCHITECTURE 8.5). Caddy reads them on each request, so nothing
// is loaded. Every Sync does it, too.
func (r *Router) SyncErrorPages(ctx context.Context) error {
	if r.Settings.ErrorPagesDir == "" {
		return nil
	}
	r.pagesMu.Lock()
	defer r.pagesMu.Unlock()
	pages, err := r.Store.ListErrorPages(ctx)
	if err != nil {
		return err
	}
	return errorpage.WriteDir(r.Settings.ErrorPagesDir, pages)
}

// DiscardAccessLog frees the disk that the access log of a deleted app
// holds. The caller syncs first, so that the proxy writes no further
// requests to the app into it.
func (r *Router) DiscardAccessLog(slug string) error {
	return caddy.DiscardAccessLog(r.Settings.AccessLogDir, slug)
}

// ForceSync loads the configuration even when it looks unchanged. It runs at
// startup, when what Caddy currently holds is unknown.
func (r *Router) ForceSync(ctx context.Context) error { return r.sync(ctx, true) }

func (r *Router) sync(ctx context.Context, force bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	// A page that cannot be written must not hold back the routes: the
	// visitors get koroku's own page instead. The status shows it.
	pagesErr := r.SyncErrorPages(ctx)
	if pagesErr != nil && r.Logger != nil {
		r.Logger.Error("writing the error pages of the apps failed; will retry", "error", pagesErr)
	}
	config, err := r.Build(ctx)
	if err != nil {
		r.recordResult(err)
		return err
	}
	sum := sha256.Sum256(config)
	if !force && r.loaded && sum == r.last {
		r.recordPagesError(pagesErr)
		return nil
	}
	if err := r.Loader.Load(ctx, config); err != nil {
		// Whatever Caddy holds now is unknown; load again next time.
		r.loaded = false
		err = fmt.Errorf("load caddy config: %w", err)
		r.recordResult(err)
		return err
	}
	r.recordResult(nil)
	r.recordPagesError(pagesErr)
	changed := !r.loaded || sum != r.last
	r.loaded, r.last = true, sum
	if r.Logger != nil && changed {
		// Periodic reloads of an unchanged configuration stay quiet.
		r.Logger.Info("caddy configuration loaded", "bytes", len(config))
	}
	return nil
}
