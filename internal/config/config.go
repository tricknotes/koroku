// Package config loads and validates the koroku configuration file.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // the binary must know Asia/Tokyo on a host without zoneinfo

	"github.com/BurntSushi/toml"
)

var memoryLimitPattern = regexp.MustCompile(`^[1-9][0-9]*[bkmg]?$`)

// DefaultPath is where koroku looks for its configuration when --config is not given.
const DefaultPath = "/etc/koroku/config.toml"

// Config is the content of config.toml.
type Config struct {
	// BaseDomain is the domain under which apps get <slug>.<BaseDomain>.
	BaseDomain string `toml:"base_domain"`
	// ConsoleHost is the hostname of the management UI. Defaults to console.<BaseDomain>.
	ConsoleHost string `toml:"console_host"`
	// ConsoleURL is the public origin of the console. It defaults to
	// https://<ConsoleHost> and only needs to be set for local development
	// (for example http://localhost:8080).
	ConsoleURL string `toml:"console_url"`
	// Listen is the address koroku binds to. It must be a loopback address in production.
	Listen string `toml:"listen"`
	// DataDir holds the SQLite database, releases, env files and logs.
	DataDir string `toml:"data_dir"`
	// PublicIP is the address custom domains must resolve to.
	PublicIP string `toml:"public_ip"`
	// MasterKeyFile holds the key used to encrypt environment variable values.
	MasterKeyFile string `toml:"master_key_file"`

	// Timezone is the IANA zone used for schedules (daily backup, log
	// archive windows) and for the dates of log files.
	Timezone string `toml:"timezone"`

	Deploy  Deploy  `toml:"deploy"`
	Caddy   Caddy   `toml:"caddy"`
	GitHub  GitHub  `toml:"github"`
	Storage Storage `toml:"storage"`
	Logs    Logs    `toml:"logs"`
	Backup  Backup  `toml:"backup"`
	Tasks   Tasks   `toml:"tasks"`
}

// Tasks holds settings of one-off commands (ARCHITECTURE 9.6).
type Tasks struct {
	// TimeoutMinutes bounds one run of a command.
	TimeoutMinutes int `toml:"timeout_minutes"`
}

// Storage is the S3-compatible object storage used for log archives and
// restic backups. Only the S3 API is used, with path-style URLs, so any
// provider that offers it works.
type Storage struct {
	Endpoint        string `toml:"endpoint"`
	Region          string `toml:"region"`
	Bucket          string `toml:"bucket"`
	AccessKeyID     string `toml:"access_key_id"`
	SecretAccessKey string `toml:"secret_access_key"`
}

// Configured reports whether object storage is set up at all.
func (s Storage) Configured() bool {
	return s.Endpoint != "" || s.Bucket != "" || s.AccessKeyID != "" || s.SecretAccessKey != ""
}

// Logs holds log collection settings.
type Logs struct {
	// Dir holds the collected logs. Defaults to <data_dir>/logs.
	Dir string `toml:"dir"`
	// RetentionDays is how long logs stay on local disk.
	RetentionDays int `toml:"retention_days"`
	// ArchiveIntervalHours is how often logs are archived to object storage.
	ArchiveIntervalHours int `toml:"archive_interval_hours"`
	// DailyLimitMB is how many MiB of log lines one service of an app may
	// write per day. The lines beyond it are dropped until the day changes.
	DailyLimitMB int `toml:"daily_limit_mb"`
}

// Backup holds backup settings. Backups need [storage] as well.
type Backup struct {
	// ResticPasswordFile holds the restic repository password (mode 0600).
	ResticPasswordFile string `toml:"restic_password_file"`
	// Hour is the local hour (in Timezone) of the daily backup.
	Hour int `toml:"hour"`
	// DrillHour is the local hour of the scheduled restore drills
	// (ARCHITECTURE 10.12).
	DrillHour int `toml:"drill_hour"`
	// DrillCPUs and DrillMemory bound the container a restore drill loads
	// a dump into.
	DrillCPUs   float64 `toml:"drill_cpus"`
	DrillMemory string  `toml:"drill_memory"`
	// DrillDownloadLimitMbps bounds, in Mbit/s, how fast a restore drill
	// downloads from the repository; 0 is no limit.
	DrillDownloadLimitMbps int `toml:"drill_download_limit_mbps"`
	// DrillAccessKeyID and DrillSecretAccessKey are an optional key that
	// can only read the bucket. Restore drills read the repository with it,
	// without locks.
	DrillAccessKeyID     string `toml:"drill_access_key_id"`
	DrillSecretAccessKey string `toml:"drill_secret_access_key"`
}

// GitHub holds the GitHub App used for login and repository access.
type GitHub struct {
	AppID        int64  `toml:"app_id"`
	ClientID     string `toml:"client_id"`
	ClientSecret string `toml:"client_secret"`
	// PrivateKeyFile is the App's private key in PEM format (mode 0600).
	PrivateKeyFile string `toml:"private_key_file"`
	// AllowedUserID is the numeric ID of the only GitHub user who may log in.
	AllowedUserID int64 `toml:"allowed_user_id"`
	// InstallationAccountIDs lists the users and organizations (by numeric
	// account ID) whose installations of the App koroku uses, besides the
	// account of AllowedUserID, which is always used. Needed when the App
	// is installed on an organization (ARCHITECTURE 5).
	InstallationAccountIDs []int64 `toml:"installation_account_ids"`
	// InstallationAccounts names such accounts by login instead. It is the
	// weaker form: a renamed account frees its login, and whoever takes
	// the name and installs the App would be accepted. An account is used
	// when either list has it; koroku serve warns when this one is set.
	InstallationAccounts []string `toml:"installation_accounts"`
	// WebhookSecret is the secret of the App's webhook, which signs push
	// events for automatic deployment (ARCHITECTURE 5.2). Empty refuses
	// every webhook delivery.
	WebhookSecret string `toml:"webhook_secret"`
	// ObsoleteRequireTwoFactor is accepted, and ignored, so that a
	// config.toml written for an older version still loads. GitHub does not
	// report the two-factor status to a GitHub App, so koroku cannot check it
	// (ARCHITECTURE 10.3); koroku serve warns when the key is present.
	ObsoleteRequireTwoFactor *bool `toml:"require_two_factor"`
}

// Configured reports whether a GitHub App is set up at all.
func (g GitHub) Configured() bool {
	return g.AppID != 0 || g.ClientID != "" || g.ClientSecret != "" || g.AllowedUserID != 0 || g.WebhookSecret != ""
}

// InstallationAccess says why koroku uses an installation of the App, or
// that it does not.
type InstallationAccess int

const (
	// InstallationIgnored: the account is not one koroku uses.
	InstallationIgnored InstallationAccess = iota
	// InstallationByLogin: only the account's login is listed
	// (installation_accounts). The account ID was not checked, so this
	// may be another account that took the name over.
	InstallationByLogin
	// InstallationByID: the account is the owner's, or its ID is listed
	// (installation_account_ids).
	InstallationByID
)

// InstallationAccess decides whether koroku uses the installation on the
// account with this ID and login (ARCHITECTURE 5). Logins compare without
// regard to case, as GitHub does.
func (g GitHub) InstallationAccess(accountID int64, login string) InstallationAccess {
	if accountID == g.AllowedUserID || slices.Contains(g.InstallationAccountIDs, accountID) {
		return InstallationByID
	}
	for _, listed := range g.InstallationAccounts {
		if strings.EqualFold(strings.TrimSpace(listed), login) {
			return InstallationByLogin
		}
	}
	return InstallationIgnored
}

// MinWebhookSecretLength is the shortest webhook secret accepted. GitHub
// takes any string; a short one could be guessed.
const MinWebhookSecretLength = 20

// Caddy holds reverse proxy settings.
type Caddy struct {
	// Enabled makes koroku load its generated configuration into Caddy.
	// Turn it off for local development without Caddy.
	Enabled bool `toml:"enabled"`
	// AdminURL is the Caddy admin API. It must be a loopback address.
	AdminURL string `toml:"admin_url"`
	// ACMECA overrides the ACME directory, for example with the Let's
	// Encrypt staging endpoint while the setup is being tested.
	ACMECA string `toml:"acme_ca"`
	// ACMEEmail is the optional contact address of the ACME account.
	ACMEEmail string `toml:"acme_email"`
	// AccessLogDir receives one access log per app (<slug>.log). Caddy
	// writes there, so its user needs write access. Empty disables them.
	AccessLogDir string `toml:"access_log_dir"`
	// ErrorPagesDir holds the error pages of the apps (ARCHITECTURE 8.5).
	// koroku creates it and writes there, Caddy reads. Empty turns the
	// pages of the apps off.
	ErrorPagesDir string `toml:"error_pages_dir"`
	// ListenIP restricts Caddy to one address (ports 80 and 443). Empty
	// means every interface. Local development uses 127.0.0.1.
	ListenIP string `toml:"listen_ip"`
	// InternalCA issues certificates from Caddy's own local CA instead of
	// ACME. Only for local development (*.localhost hostnames).
	InternalCA bool `toml:"internal_ca"`
}

// LoopbackOnly reports whether Caddy accepts connections from this host only.
func (c Caddy) LoopbackOnly() bool {
	ip := net.ParseIP(c.ListenIP)
	return ip != nil && ip.IsLoopback()
}

// Deploy holds deploy engine settings.
type Deploy struct {
	// DefaultMemoryLimit is applied to every service unless the app overrides it.
	DefaultMemoryLimit string `toml:"default_memory_limit"`
	// DiskUsageLimitPercent rejects new deployments when the data disk is fuller than this.
	DiskUsageLimitPercent int `toml:"disk_usage_limit_percent"`
	// PortRangeStart and PortRangeEnd bound the host ports assigned to apps.
	PortRangeStart int `toml:"port_range_start"`
	PortRangeEnd   int `toml:"port_range_end"`
	// PruneImages runs `docker image prune -f` after each successful deploy.
	PruneImages bool `toml:"prune_images"`
	// AllowFileRepos accepts file:// repository URLs. Only for local
	// development and tests; keep it off on a real host.
	AllowFileRepos bool `toml:"allow_file_repos"`
}

// logDiskStopMargin is how far above the deploy limit the disk usage is at
// which the log collector stops writing.
const logDiskStopMargin = 5

// LogDiskStopPercent is the usage of the data disk at or above which the log
// collector drops lines instead of writing them. It follows the limit that
// rejects deployments: deployments are refused first, and logs, which are
// what explains a full disk, are kept for a while longer.
func (c Config) LogDiskStopPercent() int {
	return min(c.Deploy.DiskUsageLimitPercent+logDiskStopMargin, 100)
}

// Default returns the configuration used for fields that are not set in the file.
func Default() Config {
	return Config{
		Listen:        "127.0.0.1:8080",
		DataDir:       "/var/lib/koroku",
		MasterKeyFile: "/etc/koroku/master.key",
		GitHub:        GitHub{PrivateKeyFile: "/etc/koroku/github-app.pem"},
		Timezone:      "Asia/Tokyo",
		Storage:       Storage{Region: "auto"},
		Logs:          Logs{RetentionDays: 14, ArchiveIntervalHours: 4, DailyLimitMB: 100},
		Backup:        Backup{ResticPasswordFile: "/etc/koroku/restic.key", Hour: 3, DrillHour: 4, DrillCPUs: 1, DrillMemory: "1g", DrillDownloadLimitMbps: 50},
		Tasks:         Tasks{TimeoutMinutes: 30},
		Caddy: Caddy{
			Enabled:      true,
			AdminURL:     "http://127.0.0.1:2019",
			AccessLogDir: "/var/log/caddy/apps",
			// Next to the data directory, which only root may enter.
			ErrorPagesDir: "/var/lib/koroku-error-pages",
		},
		Deploy: Deploy{
			DefaultMemoryLimit:    "512m",
			DiskUsageLimitPercent: 85,
			PortRangeStart:        20000,
			PortRangeEnd:          20999,
			PruneImages:           true,
		},
	}
}

// Load reads the TOML file at path, applies defaults and validates the result.
// A file that holds secrets must not be readable by group or others.
func Load(path string) (Config, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	cfg, err := Parse(string(data))
	if err != nil {
		return Config{}, err
	}
	if cfg.HasSecrets() && info.Mode().Perm()&0o077 != 0 {
		return Config{}, fmt.Errorf("config %s holds secrets but its permissions are %04o; run: chmod 600 %s",
			path, info.Mode().Perm(), path)
	}
	return cfg, nil
}

// HasSecrets reports whether the configuration itself contains credentials
// (as opposed to pointing at key files).
func (c Config) HasSecrets() bool {
	return c.GitHub.ClientSecret != "" || c.GitHub.WebhookSecret != "" || c.Storage.SecretAccessKey != "" ||
		c.Backup.DrillSecretAccessKey != ""
}

// Parse decodes TOML text, applies defaults and validates the result.
func Parse(text string) (Config, error) {
	cfg := Default()
	meta, err := toml.Decode(text, &cfg)
	if err != nil {
		return Config{}, fmt.Errorf("parse config: %w", err)
	}
	if undecoded := meta.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, len(undecoded))
		for i, k := range undecoded {
			keys[i] = k.String()
		}
		return Config{}, fmt.Errorf("parse config: unknown keys: %s", strings.Join(keys, ", "))
	}
	if cfg.ConsoleHost == "" && cfg.BaseDomain != "" {
		cfg.ConsoleHost = "console." + cfg.BaseDomain
	}
	if cfg.Logs.Dir == "" {
		cfg.Logs.Dir = filepath.Join(cfg.DataDir, "logs")
	}
	if cfg.ConsoleURL == "" && cfg.ConsoleHost != "" {
		cfg.ConsoleURL = "https://" + cfg.ConsoleHost
	}
	cfg.ConsoleURL = strings.TrimRight(cfg.ConsoleURL, "/")
	if err := cfg.Validate(); err != nil {
		return Config{}, fmt.Errorf("invalid config: %w", err)
	}
	return cfg, nil
}

// Validate reports every problem found in the configuration at once.
func (c Config) Validate() error {
	var errs []error
	if c.BaseDomain == "" {
		errs = append(errs, errors.New("base_domain is required"))
	} else if strings.ContainsAny(c.BaseDomain, "/: ") || strings.HasPrefix(c.BaseDomain, ".") {
		errs = append(errs, fmt.Errorf("base_domain %q is not a hostname", c.BaseDomain))
	}
	if host, _, err := net.SplitHostPort(c.Listen); err != nil {
		errs = append(errs, fmt.Errorf("listen %q: %w", c.Listen, err))
	} else if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		// koroku speaks plain HTTP and controls Docker; only the reverse
		// proxy on the same host may reach it.
		errs = append(errs, fmt.Errorf("listen %q must be a loopback address such as 127.0.0.1:8080", c.Listen))
	}
	if !filepath.IsAbs(c.DataDir) {
		errs = append(errs, fmt.Errorf("data_dir %q must be an absolute path", c.DataDir))
	}
	if c.PublicIP != "" && net.ParseIP(c.PublicIP) == nil {
		errs = append(errs, fmt.Errorf("public_ip %q is not an IP address", c.PublicIP))
	}
	if p := c.Deploy.DiskUsageLimitPercent; p < 1 || p > 100 {
		errs = append(errs, fmt.Errorf("deploy.disk_usage_limit_percent %d must be between 1 and 100", p))
	}
	if s, e := c.Deploy.PortRangeStart, c.Deploy.PortRangeEnd; s < 1024 || e > 65535 || s > e {
		errs = append(errs, fmt.Errorf("deploy port range %d-%d is invalid", s, e))
	}
	if u, err := url.Parse(c.ConsoleURL); c.ConsoleURL != "" &&
		(err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.Path != "" || u.RawQuery != "") {
		errs = append(errs, fmt.Errorf("console_url %q must be an origin such as https://console.example.com", c.ConsoleURL))
	}
	if _, err := time.LoadLocation(c.Timezone); err != nil || c.Timezone == "" {
		errs = append(errs, fmt.Errorf("timezone %q is not a known time zone", c.Timezone))
	}
	if st := c.Storage; st.Configured() {
		// Half-configured storage would silently skip backups.
		if u, err := url.Parse(st.Endpoint); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			errs = append(errs, fmt.Errorf("storage.endpoint %q must be a URL such as https://s3.example.com", st.Endpoint))
		} else if ip := net.ParseIP(u.Hostname()); u.Scheme == "http" && u.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback()) {
			// Logs and backups carry secrets; plain HTTP is for a local test server only.
			errs = append(errs, fmt.Errorf("storage.endpoint %q must use https", st.Endpoint))
		}
		if st.Region == "" {
			errs = append(errs, errors.New("storage.region is required"))
		}
		if st.Bucket == "" {
			errs = append(errs, errors.New("storage.bucket is required"))
		}
		if st.AccessKeyID == "" || st.SecretAccessKey == "" {
			errs = append(errs, errors.New("storage.access_key_id and storage.secret_access_key are required"))
		}
	}
	if !filepath.IsAbs(c.Logs.Dir) {
		errs = append(errs, fmt.Errorf("logs.dir %q must be an absolute path", c.Logs.Dir))
	}
	if c.Logs.RetentionDays < 1 {
		errs = append(errs, fmt.Errorf("logs.retention_days %d must be at least 1", c.Logs.RetentionDays))
	}
	if mb := c.Logs.DailyLimitMB; mb < 1 || mb > 2048 {
		// Above 2 GiB a day file gets close to the size a gzip file
		// records only modulo 4 GiB, which the collector relies on.
		errs = append(errs, fmt.Errorf("logs.daily_limit_mb %d must be between 1 and 2048", mb))
	}
	if h := c.Logs.ArchiveIntervalHours; h < 1 || h > 24 {
		errs = append(errs, fmt.Errorf("logs.archive_interval_hours %d must be between 1 and 24", h))
	}
	if !filepath.IsAbs(c.Backup.ResticPasswordFile) {
		errs = append(errs, fmt.Errorf("backup.restic_password_file %q must be an absolute path", c.Backup.ResticPasswordFile))
	}
	if c.Backup.Hour < 0 || c.Backup.Hour > 23 {
		errs = append(errs, fmt.Errorf("backup.hour %d must be between 0 and 23", c.Backup.Hour))
	}
	if c.Backup.DrillHour < 0 || c.Backup.DrillHour > 23 {
		errs = append(errs, fmt.Errorf("backup.drill_hour %d must be between 0 and 23", c.Backup.DrillHour))
	}
	if c.Backup.DrillCPUs <= 0 || c.Backup.DrillCPUs > 64 {
		errs = append(errs, fmt.Errorf("backup.drill_cpus %g must be more than 0", c.Backup.DrillCPUs))
	}
	if !memoryLimitPattern.MatchString(c.Backup.DrillMemory) {
		errs = append(errs, fmt.Errorf("backup.drill_memory %q must be a number with an optional unit (b, k, m, g), for example 1g", c.Backup.DrillMemory))
	}
	if m := c.Backup.DrillDownloadLimitMbps; m < 0 || m > 100000 {
		errs = append(errs, fmt.Errorf("backup.drill_download_limit_mbps %d must be between 0 (no limit) and 100000", m))
	}
	if (c.Backup.DrillAccessKeyID == "") != (c.Backup.DrillSecretAccessKey == "") {
		errs = append(errs, errors.New("backup.drill_access_key_id and backup.drill_secret_access_key go together"))
	}
	if m := c.Tasks.TimeoutMinutes; m < 1 || m > 1440 {
		errs = append(errs, fmt.Errorf("tasks.timeout_minutes %d must be between 1 and 1440", m))
	}
	if g := c.GitHub; g.Configured() {
		// A half-configured App would lock the console or, worse, look
		// configured while accepting nobody. Require everything.
		if g.AppID <= 0 {
			errs = append(errs, errors.New("github.app_id is required"))
		}
		if g.ClientID == "" {
			errs = append(errs, errors.New("github.client_id is required"))
		}
		if g.ClientSecret == "" {
			errs = append(errs, errors.New("github.client_secret is required"))
		}
		if !filepath.IsAbs(g.PrivateKeyFile) {
			errs = append(errs, fmt.Errorf("github.private_key_file %q must be an absolute path", g.PrivateKeyFile))
		}
		if g.AllowedUserID <= 0 {
			errs = append(errs, errors.New("github.allowed_user_id is required"))
		}
		if g.WebhookSecret != "" && len(g.WebhookSecret) < MinWebhookSecretLength {
			errs = append(errs, fmt.Errorf("github.webhook_secret must be at least %d characters; generate one with: openssl rand -hex 32", MinWebhookSecretLength))
		}
	}
	for _, id := range c.GitHub.InstallationAccountIDs {
		if id <= 0 {
			errs = append(errs, fmt.Errorf("github.installation_account_ids: %d is not an account ID (koroku check prints the IDs of the accounts the App is installed on)", id))
		}
	}
	if c.Caddy.Enabled {
		if host, err := adminHost(c.Caddy.AdminURL); err != nil {
			errs = append(errs, fmt.Errorf("caddy.admin_url %q: %w", c.Caddy.AdminURL, err))
		} else if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			// The admin API is unauthenticated and can rewrite the whole proxy.
			errs = append(errs, fmt.Errorf("caddy.admin_url %q must be a loopback address", c.Caddy.AdminURL))
		}
		if c.Caddy.AccessLogDir != "" && !filepath.IsAbs(c.Caddy.AccessLogDir) {
			errs = append(errs, fmt.Errorf("caddy.access_log_dir %q must be an absolute path", c.Caddy.AccessLogDir))
		}
		if dir := c.Caddy.ErrorPagesDir; dir != "" && (!filepath.IsAbs(dir) || strings.ContainsAny(dir, "{}")) {
			errs = append(errs, fmt.Errorf("caddy.error_pages_dir %q must be an absolute path without { and }", dir))
		}
		if c.Caddy.ListenIP != "" && net.ParseIP(c.Caddy.ListenIP) == nil {
			errs = append(errs, fmt.Errorf("caddy.listen_ip %q is not an IP address", c.Caddy.ListenIP))
		}
		if c.Caddy.ACMECA != "" && !strings.HasPrefix(c.Caddy.ACMECA, "https://") {
			errs = append(errs, fmt.Errorf("caddy.acme_ca %q must be an https URL", c.Caddy.ACMECA))
		}
	}
	if !memoryLimitPattern.MatchString(c.Deploy.DefaultMemoryLimit) {
		// A malformed value would make every deployment fail at Compose time.
		errs = append(errs, fmt.Errorf("deploy.default_memory_limit %q must be a number with an optional unit (b, k, m, g), for example 512m", c.Deploy.DefaultMemoryLimit))
	}
	return errors.Join(errs...)
}

func adminHost(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("not a valid URL")
	}
	if u.Scheme != "http" || u.Hostname() == "" {
		return "", errors.New("want http://host:port")
	}
	return u.Hostname(), nil
}

// AdminListen is the host:port form of the Caddy admin address.
func (c Caddy) AdminListen() string {
	u, err := url.Parse(c.AdminURL)
	if err != nil {
		return ""
	}
	return u.Host
}

// Location returns the configured time zone. Validate guarantees it loads.
func (c Config) Location() *time.Location {
	loc, err := time.LoadLocation(c.Timezone)
	if err != nil {
		return time.UTC
	}
	return loc
}

// DBPath is the location of the SQLite database.
func (c Config) DBPath() string { return filepath.Join(c.DataDir, "koroku.db") }

// AppsDir is the directory holding per-app releases, env files and deploy logs.
func (c Config) AppsDir() string { return filepath.Join(c.DataDir, "apps") }
