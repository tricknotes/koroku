package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestParseAppliesDefaults(t *testing.T) {
	cfg, err := Parse(`base_domain = "dev.example.com"`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.ConsoleHost != "console.dev.example.com" {
		t.Errorf("ConsoleHost = %q", cfg.ConsoleHost)
	}
	if cfg.Listen != "127.0.0.1:8080" {
		t.Errorf("Listen = %q", cfg.Listen)
	}
	if cfg.DBPath() != "/var/lib/koroku/koroku.db" {
		t.Errorf("DBPath = %q", cfg.DBPath())
	}
	if cfg.Deploy.DiskUsageLimitPercent != 85 {
		t.Errorf("DiskUsageLimitPercent = %d", cfg.Deploy.DiskUsageLimitPercent)
	}
	if cfg.Deploy.PortRangeStart != 20000 {
		t.Errorf("PortRangeStart = %d", cfg.Deploy.PortRangeStart)
	}
}

func TestParseOverrides(t *testing.T) {
	cfg, err := Parse(`
base_domain = "dev.example.com"
console_host = "admin.example.com"
listen = "127.0.0.1:9000"
data_dir = "/srv/koroku"
public_ip = "203.0.113.10"

[deploy]
default_memory_limit = "1g"
disk_usage_limit_percent = 70
`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.ConsoleHost != "admin.example.com" || cfg.Listen != "127.0.0.1:9000" || cfg.DataDir != "/srv/koroku" {
		t.Errorf("unexpected config: %+v", cfg)
	}
	if cfg.Deploy.DefaultMemoryLimit != "1g" || cfg.Deploy.DiskUsageLimitPercent != 70 {
		t.Errorf("unexpected deploy config: %+v", cfg.Deploy)
	}
	// Unset keys in a section keep their defaults.
	if cfg.Deploy.PortRangeEnd != 20999 {
		t.Errorf("PortRangeEnd = %d", cfg.Deploy.PortRangeEnd)
	}
}

func TestParseRejectsInvalid(t *testing.T) {
	cases := map[string]struct {
		text string
		want string
	}{
		"missing base domain": {``, "base_domain is required"},
		"bad base domain":     {`base_domain = "https://example.com"`, "is not a hostname"},
		"bad listen":          {"base_domain = \"example.com\"\nlisten = \"nope\"", "listen"},
		"public listen":       {"base_domain = \"example.com\"\nlisten = \"0.0.0.0:8080\"", "loopback"},
		"wildcard listen":     {"base_domain = \"example.com\"\nlisten = \":8080\"", "loopback"},
		"relative data dir":   {"base_domain = \"example.com\"\ndata_dir = \"data\"", "absolute path"},
		"bad public ip":       {"base_domain = \"example.com\"\npublic_ip = \"example.com\"", "not an IP address"},
		"unknown key":         {"base_domain = \"example.com\"\nbase_domian = \"x\"", "unknown keys: base_domian"},
		"bad disk limit":      {"base_domain = \"example.com\"\n[deploy]\ndisk_usage_limit_percent = 0", "disk_usage_limit_percent"},
		"bad port range":      {"base_domain = \"example.com\"\n[deploy]\nport_range_start = 30000", "port range"},
		"syntax error":        {`base_domain = `, "parse config"},
		"empty memory limit":  {"base_domain = \"example.com\"\n[deploy]\ndefault_memory_limit = \"\"", "default_memory_limit"},
		"bad memory limit":    {"base_domain = \"example.com\"\n[deploy]\ndefault_memory_limit = \"512 MB\"", "default_memory_limit"},
		"zero memory limit":   {"base_domain = \"example.com\"\n[deploy]\ndefault_memory_limit = \"0\"", "default_memory_limit"},
		"remote caddy admin":  {"base_domain = \"example.com\"\n[caddy]\nadmin_url = \"http://203.0.113.5:2019\"", "loopback"},
		"https caddy admin":   {"base_domain = \"example.com\"\n[caddy]\nadmin_url = \"https://127.0.0.1:2019\"", "admin_url"},
		"relative log dir":    {"base_domain = \"example.com\"\n[caddy]\naccess_log_dir = \"logs\"", "access_log_dir"},
		"relative pages dir":  {"base_domain = \"example.com\"\n[caddy]\nerror_pages_dir = \"pages\"", "error_pages_dir"},
		"plain http acme":     {"base_domain = \"example.com\"\n[caddy]\nacme_ca = \"http://ca.example.com/dir\"", "acme_ca"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(tc.text)
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not contain %q", err, tc.want)
			}
		})
	}
}

// The log collector stops writing a little above the usage that rejects
// deployments, and never above a full disk.
func TestLogDiskStopPercentFollowsTheDeployLimit(t *testing.T) {
	for limit, want := range map[int]int{85: 90, 70: 75, 95: 100, 100: 100} {
		cfg := Default()
		cfg.Deploy.DiskUsageLimitPercent = limit
		if got := cfg.LogDiskStopPercent(); got != want {
			t.Errorf("deploy limit %d%%: logs stop at %d%%, want %d%%", limit, got, want)
		}
	}
}

func TestCaddyDefaultsAndOptOut(t *testing.T) {
	cfg, err := Parse(`base_domain = "dev.example.com"`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !cfg.Caddy.Enabled || cfg.Caddy.AdminURL != "http://127.0.0.1:2019" || cfg.Caddy.AdminListen() != "127.0.0.1:2019" {
		t.Errorf("Caddy defaults = %+v", cfg.Caddy)
	}
	// With Caddy disabled its other settings are not validated.
	off, err := Parse("base_domain = \"dev.example.com\"\n[caddy]\nenabled = false\nadmin_url = \"\"")
	if err != nil || off.Caddy.Enabled {
		t.Errorf("disabled Caddy: %+v, %v", off.Caddy, err)
	}
	local, err := Parse("base_domain = \"dev.example.com\"\n[caddy]\nadmin_url = \"http://localhost:2019\"")
	if err != nil || local.Caddy.AdminListen() != "localhost:2019" {
		t.Errorf("localhost admin: %+v, %v", local.Caddy, err)
	}
}

func TestGitHubConfig(t *testing.T) {
	cfg, err := Parse(`base_domain = "dev.example.com"`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.GitHub.Configured() {
		t.Error("GitHub must not count as configured by default")
	}
	if cfg.ConsoleURL != "https://console.dev.example.com" {
		t.Errorf("ConsoleURL = %q", cfg.ConsoleURL)
	}

	full := `base_domain = "dev.example.com"
console_url = "http://localhost:8080/"
[github]
app_id = 12345
client_id = "Iv1.example"
client_secret = "example-secret"
private_key_file = "/etc/koroku/github-app.pem"
allowed_user_id = 42
`
	cfg, err = Parse(full)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !cfg.GitHub.Configured() || cfg.GitHub.AllowedUserID != 42 || cfg.ConsoleURL != "http://localhost:8080" {
		t.Errorf("config = %+v / %q", cfg.GitHub, cfg.ConsoleURL)
	}
	// A config.toml written for an older version, with the obsolete
	// require_two_factor key, still loads.
	for _, v := range []string{"true", "false"} {
		cfg, err = Parse(full + "require_two_factor = " + v + "\n")
		if err != nil || cfg.GitHub.ObsoleteRequireTwoFactor == nil {
			t.Errorf("require_two_factor = %s: %v, %+v", v, err, cfg.GitHub)
		}
	}

	// The accounts whose installations are used, by ID and (the weaker
	// form) by login.
	cfg, err = Parse(full + "installation_account_ids = [2002, 3003]\ninstallation_accounts = [\"my-org\"]\n")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !slices.Equal(cfg.GitHub.InstallationAccountIDs, []int64{2002, 3003}) ||
		!slices.Equal(cfg.GitHub.InstallationAccounts, []string{"my-org"}) {
		t.Errorf("installation accounts = %+v", cfg.GitHub)
	}
	// An ID that no account can have is a typo, not an account to ignore.
	for _, ids := range []string{"[0]", "[2002, -1]"} {
		_, err := Parse(full + "installation_account_ids = " + ids + "\n")
		if err == nil || !strings.Contains(err.Error(), "installation_account_ids") {
			t.Errorf("installation_account_ids = %s: err = %v", ids, err)
		}
	}
	// A login is not an ID: the two settings do not mix.
	if _, err := Parse(full + "installation_account_ids = [\"my-org\"]\n"); err == nil {
		t.Error("a login in installation_account_ids: expected an error")
	}

	// A partly filled section is rejected instead of half-working.
	for name, text := range map[string]string{
		"no allowed user": "[github]\napp_id = 1\nclient_id = \"a\"\nclient_secret = \"b\"",
		"no secret":       "[github]\napp_id = 1\nclient_id = \"a\"\nallowed_user_id = 42",
		"no app id":       "[github]\nclient_id = \"a\"\nclient_secret = \"b\"\nallowed_user_id = 42",
		"relative key":    "[github]\napp_id = 1\nclient_id = \"a\"\nclient_secret = \"b\"\nallowed_user_id = 42\nprivate_key_file = \"key.pem\"",
		"bad console url": "console_url = \"console.example.com\"",
		"console path":    "console_url = \"https://example.com/console\"",
	} {
		if _, err := Parse("base_domain = \"dev.example.com\"\n" + text); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	// Errors must not echo the client secret.
	_, err = Parse("base_domain = \"dev.example.com\"\n[github]\nclient_secret = \"super-secret-value\"")
	if err == nil || strings.Contains(err.Error(), "super-secret-value") {
		t.Errorf("err = %v", err)
	}

	// The webhook secret (ARCHITECTURE 5.2) is optional, long, and a secret.
	cfg, err = Parse(full + "webhook_secret = \"0123456789abcdef0123456789abcdef\"\n")
	if err != nil || cfg.GitHub.WebhookSecret == "" || !cfg.HasSecrets() {
		t.Errorf("webhook_secret: %v, %+v", err, cfg.GitHub)
	}
	_, err = Parse(full + "webhook_secret = \"short-secret\"\n")
	if err == nil || strings.Contains(err.Error(), "short-secret") {
		t.Errorf("short webhook_secret: %v", err)
	}
	// Alone it is a half-configured App.
	if _, err := Parse("base_domain = \"dev.example.com\"\n[github]\nwebhook_secret = \"0123456789abcdef0123456789abcdef\"\n"); err == nil {
		t.Error("webhook_secret without the App was accepted")
	}
}

func TestStorageLogsAndBackupConfig(t *testing.T) {
	cfg, err := Parse(`base_domain = "dev.example.com"`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Storage.Configured() {
		t.Error("storage must not count as configured by default")
	}
	if cfg.Logs.Dir != "/var/lib/koroku/logs" || cfg.Logs.RetentionDays != 14 || cfg.Logs.ArchiveIntervalHours != 4 || cfg.Logs.DailyLimitMB != 100 {
		t.Errorf("Logs = %+v", cfg.Logs)
	}
	if cfg.Backup.Hour != 3 || cfg.Backup.ResticPasswordFile != "/etc/koroku/restic.key" {
		t.Errorf("Backup = %+v", cfg.Backup)
	}
	if cfg.Tasks.TimeoutMinutes != 30 {
		t.Errorf("Tasks = %+v", cfg.Tasks)
	}
	if cfg.Timezone != "Asia/Tokyo" || cfg.Location().String() != "Asia/Tokyo" {
		t.Errorf("Timezone = %q / %v", cfg.Timezone, cfg.Location())
	}

	full := `base_domain = "dev.example.com"
data_dir = "/srv/koroku"
timezone = "UTC"
[storage]
endpoint = "https://s3.example.com"
bucket = "koroku"
access_key_id = "AKIAEXAMPLE"
secret_access_key = "example-secret-key"
[logs]
archive_interval_hours = 1
[backup]
hour = 4
`
	cfg, err = Parse(full)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !cfg.Storage.Configured() || cfg.Storage.Region != "auto" || cfg.Logs.Dir != "/srv/koroku/logs" || cfg.Backup.Hour != 4 {
		t.Errorf("config = %+v %+v %+v", cfg.Storage, cfg.Logs, cfg.Backup)
	}

	for name, text := range map[string]string{
		"no bucket":          "[storage]\nendpoint = \"https://s3.example.com\"\naccess_key_id = \"a\"\nsecret_access_key = \"b\"",
		"no credentials":     "[storage]\nendpoint = \"https://s3.example.com\"\nbucket = \"koroku\"",
		"endpoint no scheme": "[storage]\nendpoint = \"s3.example.com\"\nbucket = \"koroku\"\naccess_key_id = \"a\"\nsecret_access_key = \"b\"",
		"bad timezone":       "timezone = \"Mars/Olympus\"",
		"plain http storage": "[storage]\nendpoint = \"http://s3.example.com\"\nbucket = \"koroku\"\naccess_key_id = \"a\"\nsecret_access_key = \"b\"",
		"zero retention":     "[logs]\nretention_days = 0",
		"archive too rare":   "[logs]\narchive_interval_hours = 48",
		"no daily log limit": "[logs]\ndaily_limit_mb = 0",
		"huge daily limit":   "[logs]\ndaily_limit_mb = 4096",
		"bad backup hour":    "[backup]\nhour = 24",
		"no task timeout":    "[tasks]\ntimeout_minutes = 0",
		"task timeout > day": "[tasks]\ntimeout_minutes = 1441",
		"relative log dir":   "[logs]\ndir = \"logs\"",
	} {
		if _, err := Parse("base_domain = \"dev.example.com\"\n" + text); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	_, err = Parse("base_domain = \"dev.example.com\"\n[storage]\nsecret_access_key = \"super-secret-value\"")
	if err == nil || strings.Contains(err.Error(), "super-secret-value") {
		t.Errorf("err = %v", err)
	}
}

func TestLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(`base_domain = "dev.example.com"`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.BaseDomain != "dev.example.com" {
		t.Errorf("BaseDomain = %q", cfg.BaseDomain)
	}
	if _, err := Load(filepath.Join(t.TempDir(), "missing.toml")); err == nil {
		t.Error("expected an error for a missing file")
	}
}

func TestLoadRefusesReadableConfigWithSecrets(t *testing.T) {
	dir := t.TempDir()
	withSecret := "base_domain = \"dev.example.com\"\n[storage]\nendpoint = \"https://s3.example.com\"\nbucket = \"koroku\"\naccess_key_id = \"a\"\nsecret_access_key = \"super-secret-value\"\n"
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(withSecret), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Fatalf("world-readable config with secrets: err = %v", err)
	}
	if strings.Contains(err.Error(), "super-secret-value") {
		t.Error("the error echoes the secret")
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err != nil {
		t.Errorf("private config: %v", err)
	}
	// A config without credentials may be world-readable (development).
	plain := filepath.Join(dir, "plain.toml")
	if err := os.WriteFile(plain, []byte(`base_domain = "dev.example.com"`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(plain); err != nil {
		t.Errorf("config without secrets: %v", err)
	}
}

func TestExampleConfigIsValid(t *testing.T) {
	if _, err := Load("../../deploy/config.example.toml"); err != nil {
		t.Fatalf("deploy/config.example.toml: %v", err)
	}
}

func TestInstallationAccess(t *testing.T) {
	both := GitHub{AllowedUserID: 42, InstallationAccountIDs: []int64{2002}, InstallationAccounts: []string{" My-Org "}}
	idsOnly := GitHub{AllowedUserID: 42, InstallationAccountIDs: []int64{2002}}
	for _, tc := range []struct {
		name  string
		cfg   GitHub
		id    int64
		login string
		want  InstallationAccess
	}{
		{"the owner's own account, whatever its login", both, 42, "octo", InstallationByID},
		{"a listed ID, whatever its login", idsOnly, 2002, "renamed-org", InstallationByID},
		{"a listed ID whose login is listed too", both, 2002, "my-org", InstallationByID},
		{"a listed login, case-insensitively", both, 3003, "MY-ORG", InstallationByLogin},
		{"neither", both, 9009, "stranger", InstallationIgnored},
		// Why IDs are preferred: the login list cannot tell the account
		// that took a listed name over from the one that gave it up.
		{"another account that took a listed login over", both, 9009, "my-org", InstallationByLogin},
		{"the same account when only IDs are listed", idsOnly, 9009, "my-org", InstallationIgnored},
	} {
		if got := tc.cfg.InstallationAccess(tc.id, tc.login); got != tc.want {
			t.Errorf("%s: InstallationAccess(%d, %q) = %v, want %v", tc.name, tc.id, tc.login, got, tc.want)
		}
	}
}

func TestRestoreDrillSettings(t *testing.T) {
	cfg, err := Parse(`base_domain = "dev.example.com"`)
	if err != nil {
		t.Fatal(err)
	}
	if b := cfg.Backup; b.DrillHour != 4 || b.DrillCPUs != 1 || b.DrillMemory != "1g" || b.DrillDownloadLimitMbps != 50 {
		t.Errorf("drill defaults = %+v", b)
	}
	cfg, err = Parse(`base_domain = "dev.example.com"
[backup]
drill_hour = 2
drill_cpus = 0.5
drill_memory = "768m"
drill_download_limit_mbps = 0
drill_access_key_id = "ro"
drill_secret_access_key = "ro-secret"
`)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.HasSecrets() || cfg.Backup.DrillHour != 2 || cfg.Backup.DrillCPUs != 0.5 || cfg.Backup.DrillDownloadLimitMbps != 0 {
		t.Errorf("drill settings = %+v", cfg.Backup)
	}
	for _, bad := range []string{
		"drill_hour = 24",
		"drill_cpus = 0",
		`drill_memory = "lots"`,
		"drill_download_limit_mbps = -1",
		`drill_access_key_id = "ro"`,
	} {
		if _, err := Parse("base_domain = \"dev.example.com\"\n[backup]\n" + bad + "\n"); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
}
