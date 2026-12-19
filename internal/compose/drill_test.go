package compose

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func drillTestProject(t *testing.T, service string) Project {
	t.Helper()
	p, err := ParseProject([]byte(`{"name":"koroku-blog","services":{` + service + `}}`))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

var drillLimits = DrillLimits{CPUs: 1, MemoryBytes: 1 << 30}

func TestDrillProjectCopiesAllowedSettingsOnly(t *testing.T) {
	release := t.TempDir()
	conf := filepath.Join(release, "postgresql.conf")
	if err := os.WriteFile(conf, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	p := drillTestProject(t, `"db":{
		"image":"postgres:17",
		"environment":{"POSTGRES_PASSWORD":"s3cret"},
		"command":["postgres","-c","config_file=/etc/postgresql.conf"],
		"healthcheck":{"test":["CMD","pg_isready"],"interval":"2s"},
		"ports":[{"target":5432,"published":"5432","host_ip":"0.0.0.0"}],
		"privileged":true,
		"network_mode":"host",
		"cap_add":["SYS_ADMIN"],
		"container_name":"prod-db",
		"depends_on":{"web":{"condition":"service_started"}},
		"extra_hosts":["host.docker.internal:host-gateway"],
		"restart":"always",
		"volumes":[
			{"type":"volume","source":"pgdata","target":"/var/lib/postgresql/data"},
			{"type":"bind","source":"`+conf+`","target":"/etc/postgresql.conf","read_only":true},
			{"type":"bind","source":"`+outside+`","target":"/backup","read_only":true},
			{"type":"bind","source":"`+release+`/data","target":"/data"},
			{"type":"tmpfs","target":"/tmp","tmpfs":{"size":1048576}}
		]
	}`)
	spec, err := DrillProject(p, "db", release, "blog-42", drillLimits)
	if err != nil {
		t.Fatal(err)
	}
	if !spec.Healthcheck || spec.Service != "db" {
		t.Errorf("spec = %+v", spec)
	}
	if !reflect.DeepEqual(spec.Volumes, []string{"drill_0", "drill_1", "drill_2"}) {
		t.Errorf("volumes = %v", spec.Volumes)
	}
	var file struct {
		Services map[string]map[string]json.RawMessage `json:"services"`
		Networks map[string]struct {
			Internal bool `json:"internal"`
		} `json:"networks"`
		Volumes map[string]json.RawMessage `json:"volumes"`
	}
	if err := json.Unmarshal(spec.File, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Networks) != 1 || !file.Networks[DrillNetwork].Internal {
		t.Errorf("networks = %+v", file.Networks)
	}
	if len(file.Volumes) != 3 {
		t.Errorf("project volumes = %v", file.Volumes)
	}
	svc := file.Services["db"]
	for _, key := range []string{"ports", "privileged", "network_mode", "cap_add", "container_name", "depends_on", "extra_hosts"} {
		if _, ok := svc[key]; ok {
			t.Errorf("%s was copied into the drill project", key)
		}
	}
	for key, want := range map[string]string{
		"image":         `"postgres:17"`,
		"restart":       `"no"`,
		"pull_policy":   `"never"`,
		"cpus":          `1`,
		"mem_limit":     `1073741824`,
		"memswap_limit": `1073741824`,
		"pids_limit":    `512`,
		"networks":      `{"drill":{}}`,
		"labels":        `{"dev.koroku.drill":"blog-42"}`,
	} {
		if got := string(svc[key]); got != want {
			t.Errorf("%s = %s, want %s", key, got, want)
		}
	}
	if !strings.Contains(string(svc["environment"]), "s3cret") {
		t.Errorf("the environment is needed in the drill: %s", svc["environment"])
	}
	var mounts []map[string]any
	if err := json.Unmarshal(svc["volumes"], &mounts); err != nil {
		t.Fatal(err)
	}
	resolvedConf, _ := filepath.EvalSymlinks(conf)
	want := []map[string]any{
		{"type": "volume", "source": "drill_0", "target": "/var/lib/postgresql/data"},
		{"type": "bind", "source": resolvedConf, "target": "/etc/postgresql.conf", "read_only": true},
		{"type": "volume", "source": "drill_1", "target": "/backup"},
		{"type": "volume", "source": "drill_2", "target": "/data"},
		{"type": "tmpfs", "target": "/tmp", "tmpfs": map[string]any{"size": float64(1048576)}},
	}
	if !reflect.DeepEqual(mounts, want) {
		t.Errorf("mounts =\n %v\nwant\n %v", mounts, want)
	}
}

func TestDrillProjectKeepsNoSymlinkOutOfTheRelease(t *testing.T) {
	release := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(release, "conf")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	p := drillTestProject(t, `"db":{"image":"postgres:17","volumes":[
		{"type":"bind","source":"`+link+`","target":"/conf","read_only":true}]}`)
	spec, err := DrillProject(p, "db", release, "blog-1", drillLimits)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(spec.File), outside) || len(spec.Volumes) != 1 {
		t.Errorf("a link out of the release was kept: %s", spec.File)
	}
}

func TestDrillProjectRefusals(t *testing.T) {
	release := t.TempDir()
	cases := map[string]string{
		"secrets":   `"db":{"image":"postgres:17","secrets":[{"source":"pw","target":"/run/secrets/pw"}]}`,
		"configs":   `"db":{"image":"postgres:17","configs":[{"source":"c","target":"/c"}]}`,
		"no target": `"db":{"image":"postgres:17","volumes":[{"type":"volume","source":"x"}]}`,
	}
	for name, svc := range cases {
		_, err := DrillProject(drillTestProject(t, svc), "db", release, "blog-1", drillLimits)
		if !errors.Is(err, ErrDrillUnsupported) {
			t.Errorf("%s: err = %v, want ErrDrillUnsupported", name, err)
		}
	}
	if _, err := DrillProject(drillTestProject(t, `"db":{"build":{"context":"."}}`), "db", release, "blog-1", drillLimits); err == nil {
		t.Error("a service without an image must be refused")
	}
	if _, err := DrillProject(drillTestProject(t, `"db":{"image":"postgres:17"}`), "web", release, "blog-1", drillLimits); err == nil {
		t.Error("an unknown service must be refused")
	}
	if _, err := DrillProject(drillTestProject(t, `"db":{"image":"postgres:17"}`), "db", release, "blog-1", DrillLimits{}); err == nil {
		t.Error("missing limits must be refused")
	}
}

func TestDrillProjectHealthcheck(t *testing.T) {
	release := t.TempDir()
	for svc, want := range map[string]bool{
		`"db":{"image":"x"}`: false,
		`"db":{"image":"x","healthcheck":{"disable":true}}`:           false,
		`"db":{"image":"x","healthcheck":{"test":["NONE"]}}`:          false,
		`"db":{"image":"x","healthcheck":{"test":["CMD","true"]}}`:    true,
		`"db":{"image":"x","healthcheck":{"test":["CMD-SHELL","x"]}}`: true,
	} {
		spec, err := DrillProject(drillTestProject(t, svc), "db", release, "blog-1", drillLimits)
		if err != nil {
			t.Fatal(err)
		}
		if spec.Healthcheck != want {
			t.Errorf("%s: healthcheck = %v, want %v", svc, spec.Healthcheck, want)
		}
	}
}
