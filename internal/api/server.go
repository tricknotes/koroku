// Package api implements the HTTP interface of koroku: the JSON REST API,
// SSE streams and delivery of the embedded single-page app.
package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/tricknotes/koroku/internal/clock"
	"github.com/tricknotes/koroku/internal/config"
	"github.com/tricknotes/koroku/internal/envpresets"
	"github.com/tricknotes/koroku/internal/envreq"
	"github.com/tricknotes/koroku/internal/health"
	"github.com/tricknotes/koroku/internal/secrets"
	"github.com/tricknotes/koroku/internal/store"
	"github.com/tricknotes/koroku/internal/system"
)

// Options are the dependencies of the HTTP server.
type Options struct {
	Config config.Config
	Store  *store.Store
	System system.Prober
	// Web is the built single-page app (index.html at the root). It may be
	// nil or empty when the frontend has not been built.
	Web     fs.FS
	Logger  *slog.Logger
	Version string

	Clock clock.Clock
	// Box encrypts environment variable values.
	Box      *secrets.Box
	Deployer Deployer
	// Promoter queues promotions (ARCHITECTURE 9.7). Optional.
	Promoter Promoter
	// PushDeployer queues deployments of GitHub pushes (ARCHITECTURE 5.2).
	// Optional; without it the webhook refuses every delivery.
	PushDeployer PushDeployer
	// Refs resolves branch names for deployments. Optional.
	Refs RefResolver
	// PublicFiles reads public repositories without credentials, for
	// the variable comparison when the GitHub App cannot (ARCHITECTURE
	// 9.4). Optional.
	PublicFiles envreq.Files
	// Router reloads the reverse proxy after routing changes. Optional.
	Router Router
	// Domains verifies custom domains. Optional.
	Domains DomainChecker
	// Auth configures login and request protection.
	Auth AuthOptions
	// Ops runs start/stop/restart/delete and host cleanup.
	Ops AppOperator
	// Tasks runs one-off commands. Optional.
	Tasks TaskRunner
	// Logs serves collected runtime logs. Optional.
	Logs AppLogs
	// Backups runs backups and restores. Optional.
	Backups Backups
	// Volumes lists the named volumes of an app. Optional.
	Volumes AppVolumes
	// Compose reads the Compose setup of an app for the configuration
	// view (ARCHITECTURE 9.10). Optional.
	Compose ComposeInspector
	// Copier copies databases into staging apps. Optional.
	Copier DBCopier
	// Drills runs restore drills (ARCHITECTURE 10.12). Optional.
	Drills Drills
	// PITR reports and turns off point-in-time recovery (ARCHITECTURE
	// 10.9). Optional.
	PITR PITR
	// PITRRestorer restores to a point in time. Optional.
	PITRRestorer PITRRestorer
	// RouteStatus reports the last proxy configuration load. Optional.
	RouteStatus func() RouteStatus
	// Users resolves GitHub logins when the owner adds a member. Optional.
	Users UserLookup
	// Waker wakes sleeping apps (ARCHITECTURE 8.4). Optional.
	Waker AppWaker
	// Pulls reads pull requests for review apps (ARCHITECTURE 9.9).
	// Optional.
	Pulls PullRequests
	// HostVerifier checks the DNS of a new review app's hostname. Optional.
	HostVerifier HostVerifier
	// ReviewWatcher copies the parent's data into new review apps.
	// Optional.
	ReviewWatcher ReviewWatcher
	// Forwards counts the requests forwarded to apps on the wake path.
	// Optional.
	Forwards ForwardCounter
	// WakeHold is how long a request for a sleeping app waits for it.
	// Default DefaultWakeHold.
	WakeHold time.Duration
	// Health tells which long-running loops have stopped, for GET
	// /healthz (ARCHITECTURE 10.11). Optional.
	Health *health.Monitor
}

// Server routes HTTP requests.
type Server struct {
	cfg     config.Config
	store   *store.Store
	system  system.Prober
	web     fs.FS
	log     *slog.Logger
	version string

	clock    clock.Clock
	box      *secrets.Box
	deployer Deployer
	promoter Promoter
	// pushDeployer, webhookLimiter and deliveries serve the GitHub webhook
	// (ARCHITECTURE 5.2).
	pushDeployer   PushDeployer
	webhookLimiter *rateLimiter
	deliveries     *deliverySet
	refs           RefResolver
	router         Router
	domains        DomainChecker
	auth           AuthOptions
	ops            AppOperator
	tasks          TaskRunner
	logs           AppLogs
	backups        Backups
	volumes        AppVolumes
	compose        ComposeInspector
	copier         DBCopier
	drills         Drills
	pitr           PITR
	pitrRestorer   PITRRestorer
	users          UserLookup
	waker          AppWaker
	forwards       ForwardCounter
	wakeHold       time.Duration
	pulls          PullRequests
	hostVerifier   HostVerifier
	reviewWatcher  ReviewWatcher
	envReqs        *envreq.Reader
	// envPresets reads repositories for the create screen (ARCHITECTURE 9.8).
	envPresets *envpresets.Reader
	// publicFiles reads public repositories anonymously (Options.PublicFiles).
	publicFiles envreq.Files

	routeStatus func() RouteStatus

	health *healthCheck

	// callbackLimiter bounds OAuth code exchanges (see handleCallback).
	callbackLimiter *callbackLimiter
	// tokenLimiter bounds the requests of each API token.
	tokenLimiter *tokenLimiter
	// challenges are the open passkey dialogs (ARCHITECTURE 10.13).
	challenges *challengeSet
}

// New builds a Server.
func New(opts Options) *Server {
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	clk := opts.Clock
	if clk == nil {
		clk = clock.System{}
	}
	wakeHold := opts.WakeHold
	if wakeHold <= 0 {
		wakeHold = DefaultWakeHold
	}
	var files envreq.Files
	var presetFiles envpresets.Files
	if opts.Auth.GitHub != nil {
		files = opts.Auth.GitHub
		presetFiles = opts.Auth.GitHub
	}
	return &Server{
		envReqs:      envreq.NewReader(files, opts.PublicFiles),
		publicFiles:  opts.PublicFiles,
		envPresets:   envpresets.NewReader(presetFiles, opts.PublicFiles),
		cfg:          opts.Config,
		store:        opts.Store,
		system:       opts.System,
		web:          opts.Web,
		log:          logger,
		version:      opts.Version,
		clock:        clk,
		box:          opts.Box,
		deployer:     opts.Deployer,
		promoter:     opts.Promoter,
		refs:         opts.Refs,
		router:       opts.Router,
		domains:      opts.Domains,
		auth:         opts.Auth,
		ops:          opts.Ops,
		tasks:        opts.Tasks,
		logs:         opts.Logs,
		backups:      opts.Backups,
		volumes:      opts.Volumes,
		compose:      opts.Compose,
		copier:       opts.Copier,
		drills:       opts.Drills,
		pitr:         opts.PITR,
		pitrRestorer: opts.PITRRestorer,
		users:        opts.Users,
		waker:        opts.Waker,
		forwards:     opts.Forwards,
		pulls:        opts.Pulls,

		hostVerifier:  opts.HostVerifier,
		reviewWatcher: opts.ReviewWatcher,
		wakeHold:      wakeHold,

		routeStatus: opts.RouteStatus,

		health: &healthCheck{store: opts.Store, loops: opts.Health, clock: clk},

		callbackLimiter: newCallbackLimiter(),
		tokenLimiter:    &tokenLimiter{},
		challenges:      &challengeSet{},

		pushDeployer: opts.PushDeployer,
		// Pushes come a few at a time; the limit keeps a flood of signed or
		// unsigned deliveries from costing more than reading their bodies.
		webhookLimiter: &rateLimiter{limit: 60, window: time.Minute},
		deliveries:     newDeliverySet(deliveryLimit, deliveryTTL),
	}
}

// Handler returns the root HTTP handler.
func (s *Server) Handler() http.Handler {
	return s.recoverPanics(s.logRequests(s.wakeDispatch(s.securityHeaders(s.hostDispatch(s.guard(s.routes()), s.gateMux())))))
}

// routes registers every endpoint. The guard asks the same mux which route
// a request would reach, to decide what an API token may use.
func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	// Outside monitoring reads it without a login (ARCHITECTURE 10.11).
	mux.HandleFunc("GET "+HealthPath, s.handleHealth)
	mux.HandleFunc("GET /api/session", s.handleSession)
	mux.HandleFunc("GET /auth/github/login", s.handleLogin)
	mux.HandleFunc("GET /auth/github/callback", s.handleCallback)
	mux.HandleFunc("POST /auth/logout", s.handleLogout)
	mux.HandleFunc("GET /auth/gate", s.handleGateStart)
	mux.HandleFunc("/auth/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "no such endpoint")
	})

	// The webhook authenticates by its signature, not by a session or a
	// role (ARCHITECTURE 5.2).
	mux.HandleFunc("POST "+WebhookPath, s.handleGitHubWebhook)
	mux.HandleFunc("/webhooks/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "no such endpoint")
	})

	for _, rt := range s.apiRoutes() {
		mux.Handle(rt.pattern, s.authorize(rt.access, rt.handler))
	}

	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "no such API endpoint")
	})
	mux.Handle("/", s.spaHandler())
	return mux
}

// apiRoutes lists every API endpoint with what it requires (ARCHITECTURE
// 10.7). A route is reachable only through this table, so none can be
// added without saying who may use it.
func (s *Server) apiRoutes() []route {
	return []route{
		// Each user's own sessions, login history and API tokens; the owner
		// sees everyone's.
		{"GET /api/sessions", anyUser, s.handleListSessions},
		{"DELETE /api/sessions/{id}", anyUser, s.handleDeleteSession},
		{"POST /api/sessions/revoke-others", anyUser, s.handleRevokeOtherSessions},
		{"GET /api/login-events", anyUser, s.handleLoginEvents},
		{"GET /api/tokens", anyUser, s.handleListTokens},
		{"POST /api/tokens", anyUser, s.handleCreateToken},
		{"DELETE /api/tokens/{id}", anyUser, s.handleDeleteToken},
		// Each user's own passkeys only, for the owner too.
		{"GET /api/passkeys", anyUser, s.handleListPasskeys},
		{"POST /api/passkeys/options", anyUser, s.handlePasskeyOptions},
		{"POST /api/passkeys", anyUser, s.handleCreatePasskey},
		{"DELETE /api/passkeys/{id}", anyUser, s.handleDeletePasskey},
		{"POST /api/passkeys/confirm/options", anyUser, s.handleConfirmOptions},
		{"POST /api/passkeys/confirm", anyUser, s.handleConfirm},

		{"GET /api/members", ownerOnly, s.handleListMembers},
		{"POST /api/members", ownerOnly, s.handleAddMember},
		{"DELETE /api/members/{id}", ownerOnly, s.handleDeleteMember},
		{"PUT /api/members/{id}/roles/{slug}", ownerOnly, s.handlePutMemberRole},
		{"DELETE /api/members/{id}/roles/{slug}", ownerOnly, s.handleDeleteMemberRole},

		// The host summary of the app list; members get it without the
		// error texts, which may name other apps.
		{"GET /api/system", anyUser, s.handleSystem},
		{"GET /api/system/docker", ownerOnly, s.handleDockerUsage},
		{"GET /api/system/containers", ownerOnly, s.handleContainerResources},
		{"GET /api/system/github", ownerOnly, s.handleGitHubApp},
		{"POST /api/system/prune", ownerOnly, s.handlePrune},

		{"GET /api/repos", ownerOnly, s.handleListRepos},
		{"GET /api/repos/{owner}/{repo}/branches", onRepo(levelView), s.handleListBranches},
		{"GET /api/repos/{owner}/{repo}/commits", onRepo(levelView), s.handleListCommits},
		{"GET /api/repos/{owner}/{repo}/compose", ownerOnly, s.handleDetectCompose},
		{"GET /api/repos/{owner}/{repo}/env-presets", ownerOnly, s.handleEnvPresets},

		{"GET /api/apps", anyUser, s.handleListApps},
		{"POST /api/apps", ownerOnly, s.handleCreateApp},
		{"GET /api/apps/{slug}", onApp(levelView), s.handleGetApp},
		// A pin orders only the requesting user's app list (ARCHITECTURE 9.1).
		{"PUT /api/apps/{slug}/pin", onApp(levelView), s.handleSetPin(true)},
		{"DELETE /api/apps/{slug}/pin", onApp(levelView), s.handleSetPin(false)},
		// Owner-only settings are refused inside the handler.
		{"PATCH /api/apps/{slug}", onApp(levelManage), s.handleUpdateApp},
		// Review apps are deleted with manage (on the parent, whose roles
		// they follow); other apps by the owner only. Checked in the handler.
		{"DELETE /api/apps/{slug}", onApp(levelManage), s.handleDeleteApp},
		// Review apps of a staging app (ARCHITECTURE 9.9). Creating one
		// copies the parent's variables and data: manage, as for a copy.
		{"GET /api/apps/{slug}/review-apps", onApp(levelView), s.handleListReviewApps},
		{"POST /api/apps/{slug}/review-apps", onApp(levelManage), s.handleCreateReviewApp},
		{"GET /api/apps/{slug}/pull-requests", onApp(levelManage), s.handleListPullRequests},
		{"POST /api/apps/{slug}/start", onApp(levelDeploy), s.handleAppOperation(AppOperator.Start)},
		{"POST /api/apps/{slug}/stop", onApp(levelDeploy), s.handleAppOperation(AppOperator.Stop)},
		{"POST /api/apps/{slug}/restart", onApp(levelDeploy), s.handleAppOperation(AppOperator.Restart)},
		// Waking a sleeping app is part of starting it (ARCHITECTURE 8.4).
		{"POST /api/apps/{slug}/wake", onApp(levelDeploy), s.handleWakeApp},
		{"GET /api/apps/{slug}/services", onApp(levelView), s.handleListServices},
		{"GET /api/apps/{slug}/memory", onApp(levelView), s.handleMemoryHistory},
		{"GET /api/apps/{slug}/activity", onApp(levelView), s.handleListActivity},
		// Every value of a variable is masked, as in the key list of env.
		{"GET /api/apps/{slug}/compose", onApp(levelView), s.handleComposeView},
		{"GET /api/apps/{slug}/containers", onApp(levelView), s.handleContainers},
		// Below manage, only the keys are returned.
		{"GET /api/apps/{slug}/env", onApp(levelView), s.handleGetEnv},
		{"PUT /api/apps/{slug}/env", onApp(levelManage), s.handlePutEnv},
		{"GET /api/apps/{slug}/env/requirements", onApp(levelView), s.handleEnvRequirements},
		{"PUT /api/apps/{slug}/env/{key}", onApp(levelManage), s.handlePutEnvVar},
		{"DELETE /api/apps/{slug}/env/{key}", onApp(levelManage), s.handleDeleteEnvVar},
		// The token is never returned, so viewing needs no more than view.
		{"GET /api/apps/{slug}/registry-credential", onApp(levelView), s.handleGetRegistryCredential},
		{"PUT /api/apps/{slug}/registry-credential", onApp(levelManage), s.handlePutRegistryCredential},
		{"DELETE /api/apps/{slug}/registry-credential", onApp(levelManage), s.handleDeleteRegistryCredential},
		{"GET /api/apps/{slug}/error-page", onApp(levelView), s.handleGetErrorPage},
		{"PUT /api/apps/{slug}/error-page", onApp(levelManage), s.handlePutErrorPage},
		{"DELETE /api/apps/{slug}/error-page", onApp(levelManage), s.handleDeleteErrorPage},
		{"GET /api/apps/{slug}/deployments", onApp(levelView), s.handleListDeployments},
		// Deploying, rolling back and promoting into the app.
		{"POST /api/apps/{slug}/deployments", onApp(levelDeploy), s.handleCreateDeployment},
		{"GET /api/apps/{slug}/promotion", onApp(levelDeploy), s.handlePromotionPreview},

		{"GET /api/apps/{slug}/domains", onApp(levelView), s.handleListDomains},
		{"POST /api/apps/{slug}/domains", onApp(levelManage), s.handleAddDomain},
		{"POST /api/apps/{slug}/domains/{id}/verify", onApp(levelManage), s.handleVerifyDomain},
		{"PATCH /api/apps/{slug}/domains/{id}", onApp(levelManage), s.handleUpdateDomain},
		{"DELETE /api/apps/{slug}/domains/{id}", onApp(levelManage), s.handleDeleteDomain},

		{"GET /api/apps/{slug}/logs", onApp(levelView), s.handleLiveLogs},
		{"GET /api/apps/{slug}/logs/history", onApp(levelView), s.handleLogHistory},
		{"GET /api/apps/{slug}/logs/archives", onApp(levelView), s.handleLogArchives},
		{"GET /api/apps/{slug}/logs/archives/url", onApp(levelView), s.handleLogArchiveURL},

		// The overall backup state; members get it without the host's run
		// history.
		{"GET /api/backups", anyUser, s.handleBackupStatus},
		// There is no backup of a single app: a member who manages an app
		// may start the full run that includes it.
		{"POST /api/backups", onAnyApp(levelManage), s.handleStartBackup},
		{"GET /api/apps/{slug}/backups", onApp(levelView), s.handleListSnapshots},
		{"GET /api/apps/{slug}/backups/status", onApp(levelView), s.handleAppBackupStatus},
		{"POST /api/apps/{slug}/backups/restore", onApp(levelManage), s.handleRestoreVolume},
		{"GET /api/apps/{slug}/backups/{snapshot}/download", onApp(levelManage), s.handleDownloadDump},
		{"GET /api/apps/{slug}/restore-drills", onApp(levelView), s.handleListRestoreDrills},
		{"POST /api/apps/{slug}/restore-drills", onApp(levelManage), s.handleStartRestoreDrill},
		{"GET /api/apps/{slug}/restore-drills/{id}/log", onApp(levelView), s.handleRestoreDrillLog},
		{"GET /api/apps/{slug}/volumes", onApp(levelView), s.handleListVolumes},

		{"GET /api/apps/{slug}/db-copies", onApp(levelView), s.handleListDBCopies},
		{"GET /api/apps/{slug}/pitr", onApp(levelView), s.handlePITRStatus},
		{"GET /api/apps/{slug}/pitr/restores", onApp(levelView), s.handleListPITRRestores},
		{"POST /api/apps/{slug}/pitr/restores", onApp(levelManage), s.handleStartPITRRestore},
		{"GET /api/apps/{slug}/pitr/restores/{id}", onApp(levelView), s.handleGetPITRRestore},
		{"GET /api/apps/{slug}/pitr/restores/{id}/logs", onApp(levelView), s.handlePITRRestoreLogs},
		// The source app needs manage as well; checked in the handler.
		{"POST /api/apps/{slug}/db-copies", onApp(levelManage), s.handleStartDBCopy},
		{"POST /api/apps/{slug}/db-restores", onApp(levelManage), s.handleStartDBRestore},
		{"GET /api/db-copies/{id}", onDBCopy(levelView), s.handleGetDBCopy},
		{"GET /api/db-copies/{id}/logs", onDBCopy(levelView), s.handleDBCopyLogs},
		{"GET /api/apps/{slug}/tasks", onApp(levelView), s.handleListTasks},
		{"PUT /api/apps/{slug}/tasks", onApp(levelManage), s.handlePutTasks},
		{"GET /api/apps/{slug}/task-runs", onApp(levelView), s.handleListTaskRuns},
		{"POST /api/apps/{slug}/task-runs", onApp(levelManage), s.handleCreateTaskRun},
		{"GET /api/task-runs/{id}", onTaskRun(levelView), s.handleGetTaskRun},
		{"GET /api/task-runs/{id}/logs", onTaskRun(levelView), s.handleTaskRunLogs},
		{"POST /api/task-runs/{id}/cancel", onTaskRun(levelManage), s.handleCancelTaskRun},

		{"GET /api/deployments/{id}", onDeployment(levelView), s.handleGetDeployment},
		{"GET /api/deployments/{id}/logs", onDeployment(levelView), s.handleDeploymentLogs},
		{"POST /api/deployments/{id}/cancel", onDeployment(levelDeploy), s.handleCancelDeployment},
	}
}

type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	// Details carries structured context such as policy violations.
	Details any `json:"details,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorBody{Error: errorDetail{Code: code, Message: message}})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

// Unwrap lets http.ResponseController reach Flush on the underlying writer (SSE).
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// requestInfo carries what inner handlers learn about a request back to
// the request log.
type requestInfo struct {
	// tokenID names the API token the request used; the value never
	// reaches the log.
	tokenID string
	// login is the GitHub login of the user the request acts as.
	login string
	// appTraffic marks what arrives once for every request to an app: the
	// access gate's question and a request forwarded after a wake. The
	// proxy's access log of the app has each of them already.
	appTraffic bool
}

type requestInfoKey struct{}

func requestInfoFrom(r *http.Request) *requestInfo {
	info, _ := r.Context().Value(requestInfoKey{}).(*requestInfo)
	return info
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		info := &requestInfo{}
		next.ServeHTTP(rec, r.WithContext(context.WithValue(r.Context(), requestInfoKey{}, info)))
		// The query string is omitted on purpose: it may carry OAuth codes.
		// Headers are never logged: they carry cookies and API tokens.
		attrs := []any{
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration_ms", time.Since(start).Milliseconds(),
		}
		if info.login != "" {
			attrs = append(attrs, "user", info.login)
		}
		if info.tokenID != "" {
			attrs = append(attrs, "token_id", info.tokenID)
		}
		if r.URL.Path == HealthPath && rec.status == http.StatusOK {
			// Monitors ask every minute; only the failures are news.
			return
		}
		if info.appTraffic && rec.status < http.StatusInternalServerError {
			// As many lines as the app has requests would bury the rest
			// of the log and can run into journald's rate limit.
			return
		}
		s.log.Info("http request", attrs...)
	})
}

func (s *Server) recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if err, ok := v.(error); ok && errors.Is(err, http.ErrAbortHandler) {
					panic(v)
				}
				s.log.Error("panic in handler", "path", r.URL.Path, "panic", v, "stack", string(debug.Stack()))
				writeError(w, http.StatusInternalServerError, "internal", "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// spaHandler serves built frontend files and falls back to index.html so
// that client-side routes work on reload.
//
// The build keeps its text files gzip-compressed (name + ".gz") to hold the
// binary's size down, and leaves files that do not compress (images) as they
// are. A compressed file goes out as it is to a client that accepts gzip.
func (s *Server) spaHandler() http.Handler {
	var files http.Handler
	if s.web != nil {
		files = http.FileServerFS(s.web)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		indexGzipped, ok := s.webFile("index.html")
		if !ok {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("The frontend is not built. Run `make web` and rebuild koroku.\n"))
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name != "" && name != "index.html" {
			if gzipped, ok := s.webFile(name); ok {
				if strings.HasPrefix(name, "assets/") {
					// Vite emits content-hashed file names under assets/.
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				if gzipped {
					s.serveGzippedWebFile(w, r, name)
				} else {
					files.ServeHTTP(w, r)
				}
				return
			}
			if strings.HasPrefix(name, "assets/") {
				// A page loaded before koroku was updated asks for the
				// files of the build it came from. The page tells a missing
				// file from a script only by the status.
				http.NotFound(w, r)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-cache")
		if indexGzipped {
			s.serveGzippedWebFile(w, r, "index.html")
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.Method == http.MethodHead {
			return
		}
		index, err := fs.ReadFile(s.web, "index.html")
		if err != nil {
			return
		}
		_, _ = w.Write(index)
	})
}

// webFile reports whether the frontend build has the file name, and whether
// it is there only in its compressed form.
func (s *Server) webFile(name string) (gzipped, ok bool) {
	if s.web == nil {
		return false, false
	}
	if info, err := fs.Stat(s.web, name); err == nil && !info.IsDir() {
		return false, true
	}
	if info, err := fs.Stat(s.web, name+".gz"); err == nil && !info.IsDir() {
		return true, true
	}
	return false, false
}

// serveGzippedWebFile answers with the file the build holds as name + ".gz".
func (s *Server) serveGzippedWebFile(w http.ResponseWriter, r *http.Request, name string) {
	data, err := fs.ReadFile(s.web, name+".gz")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	ctype := mime.TypeByExtension(path.Ext(name))
	if ctype == "" {
		// Only text files are compressed, and sniffing would look at the
		// compressed bytes.
		ctype = "text/plain; charset=utf-8"
	}
	h.Set("Content-Type", ctype)
	h.Add("Vary", "Accept-Encoding")
	if acceptsGzip(r) {
		h.Set("Content-Encoding", "gzip")
		h.Set("Content-Length", strconv.Itoa(len(data)))
		if r.Method != http.MethodHead {
			_, _ = w.Write(data)
		}
		return
	}
	if r.Method == http.MethodHead {
		return
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		s.log.Error("read compressed frontend file", "name", name, "error", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	_, _ = io.Copy(w, zr)
}

// acceptsGzip reports whether the request's Accept-Encoding allows gzip.
func acceptsGzip(r *http.Request) bool {
	for _, value := range r.Header.Values("Accept-Encoding") {
		for _, item := range strings.Split(value, ",") {
			coding, params, _ := strings.Cut(strings.TrimSpace(item), ";")
			coding = strings.ToLower(strings.TrimSpace(coding))
			if coding != "gzip" && coding != "*" {
				continue
			}
			q := strings.ReplaceAll(strings.ToLower(params), " ", "")
			if v, ok := strings.CutPrefix(q, "q="); ok {
				if f, err := strconv.ParseFloat(v, 64); err == nil && f == 0 {
					continue
				}
			}
			return true
		}
	}
	return false
}
