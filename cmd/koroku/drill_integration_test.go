//go:build integration

package main

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestServeRunsARestoreDrill loads the newest dump of an app into an
// isolated project with the real koroku serve, PostgreSQL, restic and an
// S3-compatible server (ARCHITECTURE 10.12): the drill succeeds, the
// production database keeps its container and its rows, the load hook in
// the drill cannot reach the outside, and nothing of the drill is left.
func TestServeRunsARestoreDrill(t *testing.T) {
	if _, err := exec.LookPath("restic"); err != nil {
		t.Skip("restic is not installed")
	}
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl is not installed (it creates the test bucket)")
	}
	endpoint, accessKey, secretKey := startObjectStorage(t)
	bucket := "koroku-it-" + randomHex(t, 4)
	if out, err := exec.Command("curl", "--fail", "--silent", "--show-error", "--request", "PUT",
		"--aws-sigv4", "aws:amz:us-east-1:s3", "--user", accessKey+":"+secretKey,
		endpoint+"/"+bucket).CombinedOutput(); err != nil {
		t.Fatalf("create the bucket: %v: %s", err, out)
	}
	env := startServe(t, endpoint, accessKey, secretKey, bucket)

	repo := t.TempDir()
	if err := os.WriteFile(repo+"/compose.yaml", []byte(dumpRestoreApp), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "--quiet", "--initial-branch", "main"},
		{"config", "uploadpack.allowAnySHA1InWant", "true"},
		{"add", "--all"},
		{"commit", "--quiet", "-m", "PostgreSQL app"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	slug := "it-drill-" + randomHex(t, 4)
	t.Cleanup(func() {
		_ = exec.Command("docker", "compose", "-p", "koroku-"+slug, "down", "--volumes", "--remove-orphans", "--timeout", "1").Run()
	})
	// The load hook also checks that the drill's container cannot reach
	// the outside: it fails when a request to an address on the internet
	// gets through.
	load := `pg_restore --clean --if-exists --no-owner -U "$POSTGRES_USER" -d "$POSTGRES_DB" && ` +
		`if wget -q -T 3 -O /dev/null http://1.1.1.1/; then echo "the drill reached the outside" >&2; exit 1; fi && ` +
		`test "$(psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -tA -c 'SELECT count(*) FROM posts')" = 2`
	if status := env.call(http.MethodPost, "/api/apps", map[string]any{
		"slug": slug, "repo_url": "file://" + repo, "web_port": 8080,
		"dump_hook_service": "db", "dump_hook_command": `pg_dump -Fc -Z0 -U "$POSTGRES_USER" "$POSTGRES_DB"`,
		"load_hook_service": "db", "load_hook_command": load,
		"backup_exclude_volumes": []string{"pgdata"},
	}, nil); status != http.StatusCreated {
		t.Fatalf("create app: %d", status)
	}
	vars := []map[string]string{
		{"key": "POSTGRES_USER", "value": "app"}, {"key": "POSTGRES_DB", "value": "app"},
		{"key": "POSTGRES_PASSWORD", "value": "drill-test-password-1"},
	}
	if status := env.call(http.MethodPut, "/api/apps/"+slug+"/env", map[string]any{"vars": vars}, nil); status != http.StatusOK {
		t.Fatalf("set env: %d", status)
	}
	var deployment struct {
		ID     int64  `json:"id"`
		Status string `json:"status"`
		Error  string `json:"error"`
	}
	if status := env.call(http.MethodPost, "/api/apps/"+slug+"/deployments", map[string]string{"ref": "main"}, &deployment); status != http.StatusAccepted {
		t.Fatalf("deploy: %d", status)
	}
	waitFor(t, 5*time.Minute, "the deployment", func() bool {
		env.call(http.MethodGet, fmt.Sprintf("/api/deployments/%d", deployment.ID), nil, &deployment)
		return deployment.Status == "succeeded" || deployment.Status == "failed"
	})
	if deployment.Status != "succeeded" {
		t.Fatalf("deployment %s: %s", deployment.Status, deployment.Error)
	}
	psql := func(query string) string {
		t.Helper()
		out, err := exec.Command("docker", "compose", "-p", "koroku-"+slug, "exec", "-T", "db",
			"psql", "-U", "app", "-d", "app", "-tA", "-c", query).CombinedOutput()
		if err != nil {
			t.Fatalf("psql %q: %v\n%s", query, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	dbContainer := func() string {
		t.Helper()
		out, err := exec.Command("docker", "compose", "-p", "koroku-"+slug, "ps", "-q", "db").Output()
		if err != nil {
			t.Fatalf("docker compose ps: %v", err)
		}
		return strings.TrimSpace(string(out))
	}

	psql("CREATE TABLE posts (id int PRIMARY KEY, title text); INSERT INTO posts VALUES (1, 'first'), (2, 'second')")
	if status := env.call(http.MethodPost, "/api/backups", nil, nil); status != http.StatusAccepted {
		t.Fatalf("start backup: %d", status)
	}
	waitFor(t, 3*time.Minute, "the backup", func() bool {
		var st struct {
			Running bool `json:"running"`
		}
		env.call(http.MethodGet, "/api/backups", nil, &st)
		return !st.Running
	})
	// Production changes after the backup; the drill must not see it, nor
	// change it.
	psql("INSERT INTO posts VALUES (3, 'third')")
	before := dbContainer()

	type target struct {
		Kind, Target, Status, Check, Reason, Message string
		Bytes                                        int64
	}
	var drill struct {
		ID      int64    `json:"id"`
		Status  string   `json:"status"`
		Error   string   `json:"error"`
		Targets []target `json:"targets"`
	}
	if status := env.call(http.MethodPost, "/api/apps/"+slug+"/restore-drills", map[string]any{}, &drill); status != http.StatusAccepted {
		t.Fatalf("start drill: %d", status)
	}
	waitFor(t, 5*time.Minute, "the drill", func() bool {
		var list struct {
			Drills []struct {
				ID      int64    `json:"id"`
				Status  string   `json:"status"`
				Error   string   `json:"error"`
				Targets []target `json:"targets"`
			} `json:"drills"`
		}
		env.call(http.MethodGet, "/api/apps/"+slug+"/restore-drills", nil, &list)
		for _, d := range list.Drills {
			if d.ID == drill.ID {
				drill.Status, drill.Error, drill.Targets = d.Status, d.Error, d.Targets
			}
		}
		return drill.Status != "running"
	})
	if drill.Status != "succeeded" || len(drill.Targets) != 1 {
		logText, _ := os.ReadFile(fmt.Sprintf("%s/apps/%s/restore-drills/%d.log", env.dataDir, slug, drill.ID))
		t.Fatalf("drill = %+v\n%s", drill, logText)
	}
	if got := drill.Targets[0]; got.Kind != "dump" || got.Check != "loaded" || got.Bytes == 0 {
		t.Errorf("target = %+v", got)
	}

	if after := dbContainer(); after != before || after == "" {
		t.Errorf("the production database container changed: %s -> %s", before, after)
	}
	if got := psql("SELECT string_agg(title, ',' ORDER BY id) FROM posts"); got != "first,second,third" {
		t.Errorf("production rows after the drill = %q", got)
	}
	project := fmt.Sprintf("korokudrill-%s-%d", slug, drill.ID)
	if out, _ := exec.Command("docker", "ps", "-a", "--filter", "label=com.docker.compose.project="+project, "-q").Output(); strings.TrimSpace(string(out)) != "" {
		t.Errorf("drill containers left: %s", out)
	}
	if out, _ := exec.Command("docker", "volume", "ls", "-q", "--filter", fmt.Sprintf("label=dev.koroku.drill=%s-%d", slug, drill.ID)).Output(); strings.TrimSpace(string(out)) != "" {
		t.Errorf("drill volumes left: %s", out)
	}
	if out, _ := exec.Command("docker", "network", "ls", "-q", "--filter", "label=com.docker.compose.project="+project).Output(); strings.TrimSpace(string(out)) != "" {
		t.Errorf("drill networks left: %s", out)
	}
}
