// Command koroku is the control plane of the personal PaaS.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/tricknotes/koroku/internal/api"
	"github.com/tricknotes/koroku/internal/backup"
	"github.com/tricknotes/koroku/internal/caddy"
	"github.com/tricknotes/koroku/internal/clock"
	"github.com/tricknotes/koroku/internal/compose"
	"github.com/tricknotes/koroku/internal/config"
	"github.com/tricknotes/koroku/internal/deploy"
	"github.com/tricknotes/koroku/internal/domains"
	"github.com/tricknotes/koroku/internal/drain"
	"github.com/tricknotes/koroku/internal/drill"
	"github.com/tricknotes/koroku/internal/github"
	"github.com/tricknotes/koroku/internal/gitrepo"
	"github.com/tricknotes/koroku/internal/health"
	"github.com/tricknotes/koroku/internal/idle"
	"github.com/tricknotes/koroku/internal/lifecycle"
	"github.com/tricknotes/koroku/internal/logs"
	"github.com/tricknotes/koroku/internal/memo"
	"github.com/tricknotes/koroku/internal/objstore"
	"github.com/tricknotes/koroku/internal/pitr"
	"github.com/tricknotes/koroku/internal/review"
	"github.com/tricknotes/koroku/internal/routing"
	"github.com/tricknotes/koroku/internal/runner"
	"github.com/tricknotes/koroku/internal/secrets"
	"github.com/tricknotes/koroku/internal/store"
	"github.com/tricknotes/koroku/internal/system"
	"github.com/tricknotes/koroku/web"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		var status exitStatus
		if errors.As(err, &status) {
			os.Exit(int(status))
		}
		fmt.Fprintln(os.Stderr, "koroku:", err)
		os.Exit(1)
	}
}

const usage = `Usage: koroku <command> [flags]

Commands:
  serve            Run the API server and deploy worker
  check            Check the host and the external services against config.toml
  check-config     Check that config.toml can be read
  upgrade          Replace koroku with a release or a new binary once its work is done, and restart it
  install-host-files  Install the systemd unit and Caddy files of this version (koroku upgrade runs it)
  drain            Let the running koroku finish its work and start no new work
  run              Run a command in a container of an app (interactive)
  reset-passkeys   Delete the passkeys of a user who lost them all
  restore-system   Restore the database and configuration from a backup (new host)
  record-exit      Record how koroku serve ended (ExecStopPost of koroku.service)
  version          Print the version

Run "koroku <command> -h" for the flags of a command.
`

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return errors.New("a command is required")
	}
	switch args[0] {
	case "serve":
		return serve(ctx, args[1:], stderr, nil)
	case "check":
		return check(ctx, args[1:], stdout, stderr)
	case "check-config":
		return checkConfig(args[1:], stdout, stderr)
	case "upgrade":
		return upgradeCommand(ctx, args[1:], stdout, stderr)
	case "install-host-files":
		return installHostFilesCommand(ctx, args[1:], stdout, stderr)
	case "drain":
		return drainCommand(ctx, args[1:], stdout, stderr)
	case "run":
		return runConsole(ctx, args[1:], stdConsoleIO(stdout, stderr), runner.Exec{})
	case "reset-passkeys":
		return resetPasskeys(ctx, args[1:], stdout, stderr)
	case "restore-system":
		return restoreSystem(ctx, args[1:], stdout, stderr)
	case "record-exit":
		return recordExit(args[1:], stderr, os.Getenv, time.Now(), lifecycle.BootIDPath)
	case "version":
		fmt.Fprintln(stdout, version)
		return nil
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return nil
	default:
		fmt.Fprint(stderr, usage)
		return fmt.Errorf("unknown command %q", args[0])
	}
}

// newGitHubClient builds the GitHub App client from the configuration.
func newGitHubClient(cfg config.GitHub) (*github.Client, error) {
	info, err := os.Stat(cfg.PrivateKeyFile)
	if err != nil {
		return nil, fmt.Errorf("github private key: %w", err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("github private key %s: permissions %04o are too open, want 0600",
			cfg.PrivateKeyFile, info.Mode().Perm())
	}
	pemBytes, err := os.ReadFile(cfg.PrivateKeyFile)
	if err != nil {
		return nil, fmt.Errorf("github private key: %w", err)
	}
	key, err := github.ParsePrivateKey(pemBytes)
	if err != nil {
		return nil, fmt.Errorf("github private key %s: %w", cfg.PrivateKeyFile, err)
	}
	return github.New(github.Config{
		AppID:          cfg.AppID,
		PrivateKey:     key,
		ClientID:       cfg.ClientID,
		ClientSecret:   cfg.ClientSecret,
		AccountAllowed: installationAccountFilter(cfg),
	})
}

// installationAccountFilter allows the installations on the operator's own
// account and on the accounts listed in installation_account_ids (by ID) or
// installation_accounts (by login).
func installationAccountFilter(cfg config.GitHub) func(int64, string) bool {
	return func(id int64, login string) bool {
		return cfg.InstallationAccess(id, login) != config.InstallationIgnored
	}
}

// serve runs the HTTP server until ctx is canceled. When ready is non-nil it
// receives the bound address once the listener is up (used by tests).
func serve(ctx context.Context, args []string, stderr io.Writer, ready chan<- string) error {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	flags.SetOutput(stderr)
	configPath := flags.String("config", config.DefaultPath, "path to config.toml")
	insecureNoAuth := flags.Bool("insecure-no-auth", false,
		"disable login and the Origin check (local development only; anyone who can reach the port controls Docker)")
	if err := flags.Parse(args); err != nil {
		return err
	}

	logger := slog.New(slog.NewTextHandler(stderr, nil))

	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return fmt.Errorf("create data directory: %w", err)
	}
	st, err := store.Open(ctx, cfg.DBPath())
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	// API tokens issued before tokens had a user belong to the owner
	// (ARCHITECTURE 10.7).
	if err := st.AssignUnownedAPITokens(ctx, cfg.GitHub.AllowedUserID); err != nil {
		return err
	}
	recordStart(ctx, st, cfg.DataDir, version, time.Now().UTC(), lifecycle.BootIDPath, logger)

	key, created, err := secrets.LoadOrCreateKey(cfg.MasterKeyFile)
	if err != nil {
		return err
	}
	if created {
		logger.Warn("generated a new master key; back it up, env vars cannot be decrypted without it",
			"path", cfg.MasterKeyFile)
	}
	box, err := secrets.NewBox(key)
	if err != nil {
		return err
	}

	run := runner.Exec{}
	clk := clock.System{}
	// The long-running work registers here; koroku upgrade and koroku drain
	// wait for it through the control socket (ARCHITECTURE 10.10).
	gate := &drain.Gate{Now: clk.Now}
	// The long-running loops beat here; GET /healthz and the systemd
	// watchdog read it (ARCHITECTURE 10.11).
	monitor := &health.Monitor{Clock: clk}
	prober := system.Host{
		DataDir: cfg.DataDir, Runner: run,
		DockerVersions: memo.New[struct{}, string](system.DockerVersionTTL, clk),
	}
	fetcher := gitrepo.Fetcher{Runner: run, AllowFileURLs: cfg.Deploy.AllowFileRepos}

	// Routing: the whole Caddy configuration is derived from the database
	// and loaded at every start, so the database stays the only truth.
	var router *routing.Router
	if cfg.Caddy.Enabled {
		router = &routing.Router{
			Store:  st,
			Loader: &caddy.Client{AdminURL: cfg.Caddy.AdminURL},
			Settings: routing.Settings{
				BaseDomain:      cfg.BaseDomain,
				ConsoleHost:     cfg.ConsoleHost,
				ConsoleUpstream: cfg.Listen,
				AdminListen:     cfg.Caddy.AdminListen(),
				ACMECA:          cfg.Caddy.ACMECA,
				ACMEEmail:       cfg.Caddy.ACMEEmail,
				AccessLogDir:    cfg.Caddy.AccessLogDir,
				ErrorPagesDir:   cfg.Caddy.ErrorPagesDir,
				ListenIP:        cfg.Caddy.ListenIP,
				InternalCA:      cfg.Caddy.InternalCA,
			},
			Logger: logger,
		}
		if err := router.ForceSync(ctx); err != nil {
			// Caddy may still be starting; the periodic sync retries.
			logger.Error("loading the Caddy configuration failed; will retry", "error", err)
		}
	} else {
		logger.Warn("caddy.enabled is false: routes are not configured")
	}
	checker := &routing.DomainChecker{
		Store:    st,
		Verifier: domains.Verifier{PublicIP: net.ParseIP(cfg.PublicIP)},
		Clock:    clk,
		Logger:   logger,
	}

	// GitHub App: login and repository access. Without it nobody can log
	// in and only public repositories given by URL can be deployed.
	var gh *github.Client
	if cfg.GitHub.Configured() {
		gh, err = newGitHubClient(cfg.GitHub)
		if err != nil {
			return err
		}
	} else {
		logger.Warn("the [github] section is not configured: login is unavailable")
	}
	if *insecureNoAuth {
		// With Caddy in front the console is reachable from the internet;
		// without login that would hand out root on the host. A Caddy that
		// listens on loopback only (local development) is fine.
		if cfg.Caddy.Enabled && !cfg.Caddy.LoopbackOnly() {
			return errors.New("--insecure-no-auth is refused while [caddy] enabled = true, " +
				"unless [caddy] listen_ip is a loopback address: it is for local development only")
		}
		logger.Warn("AUTHENTICATION IS DISABLED (--insecure-no-auth): do not use this on a reachable host")
	}
	// Status changes of deployments go to GitHub and to point-in-time
	// recovery.
	var statusReports statusReporters
	deployOpts := deploy.Options{
		Store:            st,
		Runner:           run,
		Clock:            clk,
		Box:              box,
		System:           prober,
		Fetcher:          fetcher,
		Logger:           logger,
		AppsDir:          cfg.AppsDir(),
		BaseDomain:       cfg.BaseDomain,
		DefaultMemory:    cfg.Deploy.DefaultMemoryLimit,
		DiskLimitPercent: cfg.Deploy.DiskUsageLimitPercent,
		PruneImages:      cfg.Deploy.PruneImages,
		TaskTimeout:      time.Duration(cfg.Tasks.TimeoutMinutes) * time.Minute,
		Gate:             gate,
		Heartbeat:        monitor.Loop("deploy", 15*time.Second),
	}
	apiOpts := api.Options{
		Config:  cfg,
		Store:   st,
		System:  prober,
		Web:     web.Dist(),
		Logger:  logger,
		Version: version,
		Clock:   clk,
		Box:     box,
		Domains: checker,
		Health:  monitor,
		Auth: api.AuthOptions{
			AllowedUserID:  cfg.GitHub.AllowedUserID,
			ConsoleURL:     cfg.ConsoleURL,
			InsecureNoAuth: *insecureNoAuth,
		},
	}

	// Runtime logs: collected to local files for every app, and archived to
	// object storage when it is configured.
	accessLogDir := ""
	if cfg.Caddy.Enabled {
		accessLogDir = cfg.Caddy.AccessLogDir
	}
	// Requests to the apps, counted from their access logs, put idle apps
	// to sleep (ARCHITECTURE 8.4). The engine joins it below.
	forwards := &idle.InFlight{}
	apiOpts.Forwards = forwards
	tracker := &idle.Tracker{
		Store:        st,
		Clock:        clk,
		Logger:       logger,
		AccessLogDir: accessLogDir,
		ConsoleURL:   cfg.ConsoleURL,
		Forwarded:    forwards.Count,
	}
	if cfg.Caddy.Enabled {
		tracker.Proxy = &caddy.Client{AdminURL: cfg.Caddy.AdminURL}
	}
	collector, err := logs.New(logs.Options{
		Dir:           cfg.Logs.Dir,
		Runner:        run,
		Clock:         clk,
		Location:      cfg.Location(),
		Apps:          collectedApps(st, accessLogDir),
		ComposePlugin: logs.FindComposePlugin,
		Logger:        logger,
		RetentionDays: cfg.Logs.RetentionDays,
		MaxDayBytes:   int64(cfg.Logs.DailyLimitMB) << 20,
		DiskUsedPercent: func() (float64, error) {
			disk, err := prober.DiskUsage()
			return disk.UsedPercent, err
		},
		DiskStopPercent: cfg.LogDiskStopPercent(),
		OnAccess:        tracker.Observe,
	})
	if err != nil {
		return err
	}
	logsAPI := &appLogs{collector: collector}
	var objects *objstore.S3
	if cfg.Storage.Configured() {
		objects, err = objstore.NewS3(objstore.S3Config{
			Endpoint:        cfg.Storage.Endpoint,
			Region:          cfg.Storage.Region,
			Bucket:          cfg.Storage.Bucket,
			AccessKeyID:     cfg.Storage.AccessKeyID,
			SecretAccessKey: cfg.Storage.SecretAccessKey,
		})
		if err != nil {
			return fmt.Errorf("object storage: %w", err)
		}
		archiver, err := logs.NewArchiver(logs.ArchiverOptions{
			Collector:     collector,
			Store:         objects,
			IntervalHours: cfg.Logs.ArchiveIntervalHours,
			AppsDir:       cfg.AppsDir(),
		})
		if err != nil {
			return err
		}
		logsAPI.archiver, logsAPI.objects = archiver, objects
		archiver.Heartbeat = monitor.Loop("log-archive", 30*time.Second)
		go archiver.Run(ctx)
	} else {
		logger.Warn("the [storage] section is not configured: logs stay local and backups are disabled")
	}
	collector.Heartbeat = monitor.Loop("logs", 15*time.Second)
	go func() {
		if err := collector.Run(ctx); err != nil {
			logger.Error("the log collector stopped", "error", err)
		}
	}()
	go collector.RunMaintenance(ctx)
	apiOpts.Logs = logsAPI

	gitRefs := deploy.GitRefResolver{Fetcher: fetcher}
	apiOpts.Refs = gitRefs
	// Public repositories the App cannot see (or every repository, without
	// an App) are read anonymously for the variable comparison.
	publicGitHub, err := github.NewAnonymous("", nil)
	if err != nil {
		return fmt.Errorf("github: %w", err)
	}
	apiOpts.PublicFiles = publicGitHub
	// Adding a member resolves its login with the public users API.
	apiOpts.Users = publicGitHub
	// A deployment confirms the repository's ID before it fetches
	// (ARCHITECTURE 5): through the App, and without credentials for a
	// repository the App cannot see.
	repos := deploy.GitHubRepos{Public: publicGitHub}
	if gh != nil {
		tokens := deploy.GitHubTokens{Client: gh}
		deployOpts.Tokens = tokens
		repos.Client = gh
		gitRefs.Tokens = tokens
		apiOpts.Refs = deploy.GitHubRefResolver{Client: gh, Fallback: gitRefs}
		apiOpts.Auth.GitHub = gh
		apiOpts.Pulls = gh
		// Mirror deployments into the repositories' GitHub deployments
		// (ARCHITECTURE 5.1). Best effort, off the deploy path.
		ghDeployments := deploy.NewGitHubDeployments(deploy.GitHubDeploymentsOptions{
			Store:      st,
			Client:     gh,
			Clock:      clk,
			Logger:     logger,
			ConsoleURL: cfg.ConsoleURL,
			BaseDomain: cfg.BaseDomain,
		})
		statusReports = append(statusReports, ghDeployments)
		go ghDeployments.Run(ctx)
		if len(cfg.GitHub.InstallationAccounts) > 0 {
			logger.Warn("github.installation_accounts matches accounts by login, and a login given up in a rename can be taken by another account: " +
				"list the account IDs in github.installation_account_ids instead and remove installation_accounts (koroku check prints the IDs)")
		}
		if cfg.GitHub.ObsoleteRequireTwoFactor != nil {
			logger.Warn("github.require_two_factor is no longer used and can be removed from config.toml: " +
				"GitHub does not report the two-factor status to a GitHub App, so GitHub enforces it at sign-in instead")
		}
	}
	deployOpts.Repos = repos
	// Assign the interfaces only when there is a router: a nil *Router
	// stored in an interface would not compare equal to nil.
	if router != nil {
		checker.Router = router
		deployOpts.Router = router
		apiOpts.Router = router
		apiOpts.RouteStatus = func() api.RouteStatus {
			status := router.Status()
			return api.RouteStatus{LastLoadedAt: status.LastLoadedAt, LastError: status.LastError}
		}
	}
	// Listing an app's volumes takes Docker only, so it does not depend on
	// the backup configuration below.
	apiOpts.Volumes = appVolumes{runner: run}
	// Backups need object storage and the restic password. The backup
	// service stops and starts apps through the engine, and the engine
	// calls the backup service before a deploy, so the controller gets its
	// engine once both exist.
	controller := &appController{store: st}
	var backups *backupService
	if ok, reason := backupsConfigured(cfg); ok {
		if err := st.FailInterruptedBackupRuns(ctx, clk.Now()); err != nil {
			return err
		}
		backups, err = newBackupService(ctx, cfg, filepath.Dir(*configPath), st,
			backupDeps{runner: run, clock: clk, logger: logger, controller: controller, gate: gate})
		if err != nil {
			return err
		}
		deployOpts.Backup = backups
		deployOpts.CopyBackups = backups
		deployOpts.PITRSnapshots = backups
		apiOpts.Backups = backups
	} else {
		logger.Warn("backups are disabled: " + reason)
	}

	pitrReports := &pitrReporter{store: st, gate: gate}
	deployOpts.Status = append(statusReports, pitrReports)
	deployOpts.PITR = pitrReports
	deployOpts.TrashDir = filepath.Join(cfg.DataDir, "restore-trash")
	engine := deploy.New(deployOpts)
	controller.engine = engine
	// Point-in-time recovery of PostgreSQL services (ARCHITECTURE 10.9):
	// its snapshots go to the backup repository, so it runs with backups.
	if backups != nil {
		pitrService := pitr.New(pitr.Options{
			Store: st, Repo: backups.manager, Engine: engine, Runner: run, Clock: clk, Logger: logger,
			AppsDir: deployOpts.AppsDir, Hour: cfg.Backup.Hour, Location: cfg.Location(), Gate: gate,
			Heartbeat: monitor.Loop("pitr", 30*time.Second),
			DiskFull: func() bool {
				disk, err := prober.DiskUsage()
				return err == nil && disk.UsedPercent >= float64(cfg.LogDiskStopPercent())
			},
		})
		pitrReports.service = pitrService
		apiOpts.PITR = pitrService
		go func() {
			if err := pitrService.Run(ctx); err != nil && ctx.Err() == nil {
				logger.Error("point-in-time recovery stopped", "error", err)
			}
		}()
	}
	if backups != nil {
		backups.scheduler.Heartbeat = monitor.Loop("backup", 30*time.Second)
		go func() {
			if err := backups.scheduler.Run(ctx); err != nil && ctx.Err() == nil {
				logger.Error("the backup scheduler stopped", "error", err)
			}
		}()
	}
	apiOpts.Deployer = engine
	apiOpts.Promoter = engine
	apiOpts.PushDeployer = engine
	apiOpts.Ops = engine
	apiOpts.Copier = engine
	apiOpts.PITRRestorer = engine
	apiOpts.Tasks = engine
	apiOpts.Waker = engine
	// Review apps: the parent's data is copied after the first deployment
	// and the pull requests are read again (ARCHITECTURE 9.9).
	reviewWatcher := review.New(review.Watcher{Store: st, Copier: engine, Clock: clk, Logger: logger})
	if gh != nil {
		reviewWatcher.Pulls = gh
	}
	apiOpts.ReviewWatcher = reviewWatcher
	apiOpts.HostVerifier = checker.Verifier
	go reviewWatcher.Run(ctx)
	tracker.Sleeper = engine
	if backups != nil {
		tracker.Busy = backups.Running
	}
	if accessLogDir != "" {
		tracker.Heartbeat = monitor.Loop("idle", idle.DefaultInterval)
		go tracker.Run(ctx, idle.DefaultInterval)
	} else {
		// Requests cannot be counted; the API refuses the setting.
		logger.Info("apps do not sleep while idle: Caddy writes no per-app access logs")
	}
	apiOpts.Compose = engine
	// Restore drills (ARCHITECTURE 10.12). Without backups the service
	// still answers the console, which says that backups are off.
	drillOpts := drill.Options{
		Store:    st,
		Releases: engine,
		Runner:   run,
		Clock:    clk,
		Logger:   logger,
		AppsDir:  deployOpts.AppsDir,
		WorkDir:  filepath.Join(cfg.DataDir, "restore-drills"),
		Limits: compose.DrillLimits{
			CPUs:        cfg.Backup.DrillCPUs,
			MemoryBytes: drillMemoryBytes(cfg.Backup.DrillMemory),
		},
		DiskLimitPercent: float64(cfg.Deploy.DiskUsageLimitPercent),
		VolumeNames: func(ctx context.Context, app store.App) ([]string, error) {
			return backup.VolumeNames(ctx, run, app.ProjectName())
		},
		MemAvailable: prober.MemAvailable,
		Hour:         cfg.Backup.DrillHour,
		Location:     cfg.Location(),
		Heartbeat:    monitor.Loop("restore-drill", 30*time.Second),
	}
	if backups != nil {
		drillOpts.Repository = drillRepository{manager: backups.manager}
	}
	drills, err := drill.New(drillOpts)
	if err != nil {
		return err
	}
	drills.Recover(ctx)
	apiOpts.Drills = drillAPI{service: drills}
	go func() {
		if err := drills.Run(ctx); err != nil && ctx.Err() == nil {
			logger.Error("the restore drill schedule stopped", "error", err)
		}
	}()
	go engine.RunMaintenance(ctx)
	// Memory use history for the limit guidance (ARCHITECTURE 9.5).
	go engine.NewMemorySampler().Run(ctx)
	// Registered tasks with a schedule (ARCHITECTURE 9.6), read in the same
	// time zone as the backup schedule.
	taskScheduler := engine.NewTaskScheduler(cfg.Location())
	taskScheduler.Heartbeat = monitor.Loop("tasks", deploy.TaskSchedulePoll)
	go taskScheduler.Run(ctx)
	srv := api.New(apiOpts)
	checker.Heartbeat = monitor.Loop("domains", routing.RecheckInterval)
	go checker.Run(ctx, routing.RecheckInterval)

	// The worker stops when ctx is canceled; a running deployment is then
	// recorded as interrupted.
	workerDone := make(chan error, 1)
	go func() { workerDone <- engine.Run(ctx) }()

	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.Listen, err)
	}
	httpServer := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	// Without the control socket koroku runs on; only koroku upgrade and
	// koroku drain need it.
	controlServer := &http.Server{
		Handler:           controlHandler(gate, engine.Notify, version, logger),
		ReadHeaderTimeout: 10 * time.Second,
	}
	if l, err := listenControl(controlSocketPath(cfg.DataDir)); err != nil {
		logger.Error("koroku upgrade and koroku drain are unavailable", "error", err)
	} else {
		go func() { _ = controlServer.Serve(l) }()
		defer func() { _ = controlServer.Close() }()
	}
	logger.Info("koroku listening", "addr", listener.Addr().String(), "version", version)
	if ready != nil {
		ready <- listener.Addr().String()
	}

	serveErr := make(chan error, 1)
	go func() { serveErr <- httpServer.Serve(listener) }()
	stopping := notifyReady(ctx, newSelfCheck(listener.Addr().String(), cfg.ConsoleHost, monitor), logger)

	select {
	case err := <-serveErr:
		return fmt.Errorf("http server: %w", err)
	case err := <-workerDone:
		if err != nil {
			return fmt.Errorf("deploy worker: %w", err)
		}
	case <-ctx.Done():
	}
	logger.Info("koroku shutting down")
	stopping()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Log streams stay open for as long as a client listens; do not wait
	// for them beyond the grace period.
	if err := httpServer.Shutdown(shutdownCtx); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("shutdown: %w", err)
	}
	select {
	case <-workerDone:
	case <-time.After(45 * time.Second):
		logger.Warn("the deploy worker did not stop in time")
	}
	return nil
}
