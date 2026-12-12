package api

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/tricknotes/koroku/internal/deploy"
	"github.com/tricknotes/koroku/internal/store"
	"github.com/tricknotes/koroku/internal/system"
)

// RouteStatus reports the last attempt to load routes into the proxy.
type RouteStatus struct {
	LastLoadedAt *time.Time
	LastError    string
}

// LogArchiveStatus reports the state of the log archiver.
type LogArchiveStatus struct {
	Configured    bool       `json:"configured"`
	LastSuccessAt *time.Time `json:"last_success_at"`
	LastError     string     `json:"last_error"`
	// NextRunAt is when the next scheduled archive run starts; nil when
	// archiving is not configured.
	NextRunAt *time.Time `json:"next_run_at"`
}

// HostInspector reports Docker disk usage.
type HostInspector interface {
	DockerDiskUsage(ctx context.Context) ([]deploy.DiskUsageItem, error)
}

type caddyStatusJSON struct {
	Enabled      bool       `json:"enabled"`
	LastLoadedAt *time.Time `json:"last_loaded_at"`
	LastError    string     `json:"last_error"`
}

type systemResponse struct {
	Version    string `json:"version"`
	BaseDomain string `json:"base_domain"`
	system.Info
	DiskLimitPercent int              `json:"disk_limit_percent"`
	LogArchive       LogArchiveStatus `json:"log_archive"`
	Caddy            caddyStatusJSON  `json:"caddy"`
	// Webhook is where the GitHub App delivers pushes for automatic
	// deployment (ARCHITECTURE 5.2).
	Webhook webhookStatusJSON `json:"webhook"`
	// IdleSleep says whether apps can sleep while idle on this host
	// (ARCHITECTURE 8.4).
	IdleSleep idleSleepStatusJSON `json:"idle_sleep"`
	// MemoryReservation totals what production apps reserve (ARCHITECTURE
	// 6.2); nil for members, as it names other apps.
	MemoryReservation *memoryReservationJSON `json:"memory_reservation"`
	// Starts lists koroku's newest starts (ARCHITECTURE 10.11); nil for
	// members, like the rest of the system screen.
	Starts []korokuStartJSON `json:"starts"`
	// UnexpectedRestart is the newest start within a day after a process
	// that did not stop on purpose; it concerns every app on the host.
	UnexpectedRestart *korokuStartJSON `json:"unexpected_restart"`
}

// shownStarts is how many starts the system screen lists.
const shownStarts = 20

// unexpectedRestartWindow is how long the console warns after koroku came
// back from an unexpected end.
const unexpectedRestartWindow = 24 * time.Hour

type korokuStartJSON struct {
	StartedAt    time.Time  `json:"started_at"`
	Version      string     `json:"version"`
	HostRebooted bool       `json:"host_rebooted"`
	PreviousEnd  string     `json:"previous_end"`
	Unexpected   bool       `json:"unexpected"`
	Result       string     `json:"result"`
	ExitCode     string     `json:"exit_code"`
	ExitStatus   string     `json:"exit_status"`
	StoppedAt    *time.Time `json:"stopped_at"`
}

func startJSON(st store.KorokuStart) korokuStartJSON {
	return korokuStartJSON{
		StartedAt: st.StartedAt, Version: st.Version, HostRebooted: st.HostRebooted,
		PreviousEnd: st.PreviousEnd, Unexpected: store.UnexpectedEnd(st.PreviousEnd),
		Result: st.Result, ExitCode: st.ExitCode, ExitStatus: st.ExitStatus, StoppedAt: st.StoppedAt,
	}
}

type idleSleepStatusJSON struct {
	// Available is false without per-app access logs: requests cannot
	// be counted then.
	Available bool `json:"available"`
}

// idleSleepAvailable reports whether requests to the apps can be counted:
// Caddy routes them and writes a per-app access log (ARCHITECTURE 8.4).
func (s *Server) idleSleepAvailable() bool {
	return s.cfg.Caddy.Enabled && s.cfg.Caddy.AccessLogDir != ""
}

// reservationMarginBytes is left free on top of the reservations for the
// host itself, builds and staging apps before the system screen warns.
const reservationMarginBytes = 1 << 30

type memoryReservationJSON struct {
	TotalBytes int64 `json:"total_bytes"`
	// NextTotalBytes is the total once every app is deployed with its
	// saved settings; an app whose next reservations are unknown counts
	// with what it reserves now.
	NextTotalBytes int64 `json:"next_total_bytes"`
	MarginBytes    int64 `json:"margin_bytes"`
	// Warning is set when the reservations plus the margin exceed the
	// host's memory.
	Warning bool                 `json:"warning"`
	Apps    []appReservationJSON `json:"apps"`
}

type appReservationJSON struct {
	Slug        string           `json:"slug"`
	Environment string           `json:"environment"`
	TotalBytes  int64            `json:"total_bytes"`
	Services    map[string]int64 `json:"services"`
	// NextTotalBytes and NextServices are what the next deployment
	// reserves with the saved settings; nil when the running release did
	// not record its services' memory shapes.
	NextTotalBytes *int64           `json:"next_total_bytes"`
	NextServices   map[string]int64 `json:"next_services"`
}

type webhookStatusJSON struct {
	URL string `json:"url"`
	// SecretConfigured says whether [github] webhook_secret is set; without
	// it every delivery is refused.
	SecretConfigured bool `json:"secret_configured"`
}

func (s *Server) handleSystem(w http.ResponseWriter, r *http.Request) {
	resp := systemResponse{
		Version:          s.version,
		BaseDomain:       s.cfg.BaseDomain,
		Info:             s.system.Info(r.Context()),
		DiskLimitPercent: s.cfg.Deploy.DiskUsageLimitPercent,
		Caddy:            caddyStatusJSON{Enabled: s.cfg.Caddy.Enabled},
		Webhook: webhookStatusJSON{
			URL:              s.cfg.ConsoleURL + WebhookPath,
			SecretConfigured: s.cfg.GitHub.WebhookSecret != "",
		},
		IdleSleep: idleSleepStatusJSON{Available: s.idleSleepAvailable()},
	}
	if s.logs != nil {
		resp.LogArchive = s.logs.ArchiveStatus()
	}
	if s.routeStatus != nil {
		status := s.routeStatus()
		resp.Caddy.LastLoadedAt, resp.Caddy.LastError = status.LastLoadedAt, status.LastError
	}
	switch last, err := s.store.LatestUnexpectedStart(r.Context(), s.clock.Now().Add(-unexpectedRestartWindow)); {
	case err == nil:
		start := startJSON(last)
		resp.UnexpectedRestart = &start
	case !errors.Is(err, store.ErrNotFound):
		s.internalError(w, r, err)
		return
	}
	if !isOwner(r) {
		// The error texts may name other apps' hosts and objects.
		resp.LogArchive.LastError, resp.Caddy.LastError = "", ""
	} else {
		starts, err := s.store.ListKorokuStarts(r.Context(), shownStarts)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		resp.Starts = make([]korokuStartJSON, 0, len(starts))
		for _, st := range starts {
			resp.Starts = append(resp.Starts, startJSON(st))
		}
		reservation, err := s.memoryReservation(r.Context(), resp.Memory)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		resp.MemoryReservation = &reservation
	}
	writeJSON(w, http.StatusOK, resp)
}

// memoryReservation sums what the running releases of the apps that are
// not stopped reserve. An app waiting to be started again reserves the
// same once it runs, so only a stopped app is left out.
func (s *Server) memoryReservation(ctx context.Context, host *system.Memory) (memoryReservationJSON, error) {
	out := memoryReservationJSON{MarginBytes: reservationMarginBytes, Apps: []appReservationJSON{}}
	apps, err := s.store.ListApps(ctx)
	if err != nil {
		return out, err
	}
	var ids []int64
	for _, app := range apps {
		if app.CurrentDeploymentID != nil && app.DesiredState != store.DesiredStopped {
			ids = append(ids, *app.CurrentDeploymentID)
		}
	}
	recorded, err := s.store.DeploymentMemoryReservations(ctx, ids...)
	if err != nil {
		return out, err
	}
	shapes, err := s.store.DeploymentMemoryShapes(ctx, ids...)
	if err != nil {
		return out, err
	}
	sum := func(services map[string]int64) (total int64) {
		for _, bytes := range services {
			total += bytes
		}
		return total
	}
	for _, app := range apps {
		if app.CurrentDeploymentID == nil || app.DesiredState == store.DesiredStopped {
			continue
		}
		services := recorded[*app.CurrentDeploymentID]
		if services == nil {
			services = map[string]int64{}
		}
		entry := appReservationJSON{
			Slug: app.Slug, Environment: app.Environment, TotalBytes: sum(services), Services: services,
		}
		next := entry.TotalBytes
		if appShapes, ok := shapes[*app.CurrentDeploymentID]; ok {
			entry.NextServices = deploy.NextReservations(app, s.cfg.Deploy.DefaultMemoryLimit, appShapes)
			next = sum(entry.NextServices)
			entry.NextTotalBytes = &next
		}
		// An app that reserves nothing now is listed when its next
		// deployment will.
		if entry.TotalBytes == 0 && next == 0 {
			continue
		}
		out.TotalBytes += entry.TotalBytes
		out.NextTotalBytes += next
		out.Apps = append(out.Apps, entry)
	}
	slices.SortStableFunc(out.Apps, func(a, b appReservationJSON) int {
		return cmp.Or(cmp.Compare(b.TotalBytes, a.TotalBytes), cmp.Compare(a.Slug, b.Slug))
	})
	if host != nil && host.TotalBytes > 0 {
		out.Warning = uint64(out.TotalBytes+out.MarginBytes) > host.TotalBytes
	}
	return out, nil
}

func (s *Server) handleDockerUsage(w http.ResponseWriter, r *http.Request) {
	items, err := s.ops.DockerDiskUsage(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if items == nil {
		items = []deploy.DiskUsageItem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleContainerResources(w http.ResponseWriter, r *http.Request) {
	resources, err := s.ops.ContainerResources(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if resources.Groups == nil {
		resources.Groups = []deploy.ResourceGroup{}
	}
	writeJSON(w, http.StatusOK, resources)
}
