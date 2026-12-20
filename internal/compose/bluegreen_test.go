package compose

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func blueGreenParams(p Project) OverrideParams {
	return OverrideParams{
		Project:    p,
		WebService: "web", WebPort: 3000, HostPort: 20001,
		EnvFile:        "/var/lib/koroku/apps/blog/env",
		DefaultMemory:  "512m",
		ProjectName:    "koroku-blog",
		ReleaseTag:     "r43",
		Production:     true,
		ReleaseEnvFile: "/var/lib/koroku/apps/blog/env.release",
		BlueGreen: &BlueGreenParams{
			ComposeFile: "compose.yaml",
			AltHostPort: 20002,
		},
	}
}

func TestBlueGreenOverrideGolden(t *testing.T) {
	params := blueGreenParams(loadProject(t, "rails-postgres"))
	got, err := Override(params)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "rails-postgres.bluegreen.override.yaml", got)

	// The database keeps its configuration from one release to the next:
	// it does not read the commit variables.
	if want := []string{"migrate", "web", "web-blue", "web-green", "worker"}; !slices.Equal(params.ReleaseEnvServices(), want) {
		t.Errorf("ReleaseEnvServices = %v, want %v", params.ReleaseEnvServices(), want)
	}
	// Reservations are recorded under the public service, once.
	if _, ok := params.Reservations()["web"]; !ok || len(params.Reservations()) != 3 {
		t.Errorf("Reservations = %v", params.Reservations())
	}

	// An image-only public service keeps its image and pull policy; a
	// service whose image follows the commit reads the commit variables.
	image := blueGreenParams(loadProject(t, "image-only"))
	image.WebPort = 80
	image.ReleaseTag = ""
	image.Production = false
	image.CommitServices = []string{"cache"}
	got, err = Override(image)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "image-only.bluegreen.override.yaml", got)

	bad := blueGreenParams(loadProject(t, "rails-postgres"))
	bad.BlueGreen.AltHostPort = bad.HostPort
	if _, err := Override(bad); err == nil {
		t.Error("the same port for both colours was accepted")
	}
}

func TestCheckBlueGreen(t *testing.T) {
	var b strings.Builder
	for _, v := range CheckBlueGreen(loadProject(t, "bluegreen-violations"), "web") {
		if v.Relaxable {
			t.Errorf("%s must not be relaxable", v)
		}
		b.WriteString(v.String() + "\n")
	}
	checkGolden(t, "bluegreen-violations.policy.txt", []byte(b.String()))

	if got := CheckBlueGreen(loadProject(t, "rails-postgres"), "web"); len(got) != 0 {
		t.Errorf("rails-postgres: %v", got)
	}
	// A one-shot public service cannot be replaced side by side.
	oneShot := loadProject(t, "rails-postgres")
	if got := CheckBlueGreen(oneShot, "migrate"); len(got) != 2 || !strings.Contains(got[0].Message, "one-shot") {
		t.Errorf("one-shot: %v", got)
	}

	output := `cannot extend service "web-blue" in /x/koroku.override.yaml: service "web" not found in compose.yaml`
	if !ExtendsFailure(output, "web") || ExtendsFailure(output, "app") || ExtendsFailure("yaml: line 3", "web") {
		t.Error("ExtendsFailure")
	}
}

// TestBlueGreenPolicyPorts checks the merged project of a blue/green
// release: each colour publishes its own port, the public service none.
func TestBlueGreenPolicyPorts(t *testing.T) {
	bind := func(port string) []Port {
		return []Port{{HostIP: "127.0.0.1", Target: 3000, Published: port, Protocol: "tcp"}}
	}
	params := PolicyParams{
		WebService: "web", WebPort: 3000, HostPort: 20001,
		BlueGreen: true, AltHostPort: 20002,
		EnvFile: "/apps/blog/env", ReleaseEnvFile: "/apps/blog/env.release",
		ReleaseDir: "/apps/blog/releases/43",
	}
	release := []EnvFile{{Path: "/apps/blog/env"}, {Path: "/apps/blog/env.release"}}
	good := Project{Services: map[string]Service{
		"web":       {EnvFiles: release, StopGracePeriodRaw: "4m"},
		"web-blue":  {Ports: bind("20001"), EnvFiles: release, StopGracePeriodRaw: "4m"},
		"web-green": {Ports: bind("20002"), EnvFiles: release, StopGracePeriodRaw: "4m"},
		"db":        {StopGracePeriodRaw: "4m"},
	}}
	if r := CheckPolicy(good, params); !r.OK() {
		t.Errorf("good project: %v", r.Violations)
	}

	swapped := Project{Services: map[string]Service{
		"web":       {Ports: bind("20001")},
		"web-blue":  {Ports: bind("20002")},
		"web-green": {Ports: bind("20001")},
	}}
	r := CheckPolicy(swapped, params)
	var services []string
	for _, v := range r.Violations {
		if v.Rule == RulePortExposure {
			services = append(services, v.Service)
		}
	}
	if !slices.Equal(services, []string{"web", "web-blue", "web-green"}) {
		t.Errorf("port findings = %v", r.Violations)
	}
}

// TestBlueGreenPolicyChecksColoredServices checks that the coloured copies
// are judged like every other service. Both fixtures are what a real
// `docker compose config` prints for a repository file with the blue/green
// override laid over it: an ordinary app, and a repository that defines
// web-blue itself behind a profile (bluegreen-escape.compose.yaml), which
// Compose merges with the override's copy.
func TestBlueGreenPolicyChecksColoredServices(t *testing.T) {
	params := PolicyParams{
		ReleaseDir:  "/var/lib/koroku/apps/shop/releases/43",
		ProjectName: "koroku-shop",
		EnvFile:     "/var/lib/koroku/apps/shop/env", ReleaseEnvFile: "/var/lib/koroku/apps/shop/env.release",
		WebService: "web", WebPort: 3000, HostPort: 20001,
		BlueGreen: true, AltHostPort: 20002,
	}
	ordinary := loadProject(t, "bluegreen-merged")
	if !slices.Equal(ordinary.ServiceNames(), []string{"db", "web", "web-blue", "web-green", "worker"}) {
		t.Fatalf("services = %v", ordinary.ServiceNames())
	}
	relaxed := params
	relaxed.Relax = true
	if r := CheckPolicy(ordinary, params); !r.OK() {
		t.Errorf("an ordinary blue/green release is refused: %v", r.Violations)
	} else if r := CheckPolicy(ordinary, relaxed); len(r.Waived) != 0 {
		t.Errorf("an ordinary blue/green release has findings: %v", r.Waived)
	}

	params.WebPort = 80
	strict := CheckPolicy(loadProject(t, "bluegreen-escape"), params)
	checkGolden(t, "bluegreen-escape.policy.txt", renderPolicy(strict))
	found := map[string]bool{}
	for _, v := range strict.Violations {
		if v.Service != "web-blue" {
			t.Errorf("unexpected finding: %s", v)
		}
		found[v.Rule] = true
	}
	for _, rule := range []string{
		RulePrivileged, RuleHostPID, RuleBindOutside, // judged with the ports
		RuleCapability, RuleSecurityOpt, // judged with the other settings
		RuleUnsupported, // the list of allowed settings
	} {
		if !found[rule] {
			t.Errorf("web-blue passes the rule %s:\n%s", rule, renderPolicy(strict))
		}
	}
}

func TestCheckColoredNames(t *testing.T) {
	for _, tc := range []struct {
		name  string
		web   string
		files map[string]string
		want  []string
	}{
		{name: "no coloured name", web: "web", files: map[string]string{
			"compose.yaml": "services:\n  web:\n    image: busybox\n  web-bluegreen:\n    image: busybox\n  blue:\n    image: busybox\n",
		}},
		{name: "the colours of another service", web: "app", files: map[string]string{
			"compose.yaml": "services:\n  app:\n    image: busybox\n  web-blue:\n    image: busybox\n",
		}},
		{name: "behind a profile", web: "web", files: map[string]string{
			"compose.yaml": "services:\n  web:\n    image: busybox\n  web-blue:\n    profiles: [never]\n    image: busybox\n    privileged: true\n",
		}, want: []string{"web-blue"}},
		{name: "in an included file", web: "web", files: map[string]string{
			"compose.yaml":     "include: [infra/extra.yaml]\nservices:\n  web:\n    image: busybox\n",
			"infra/extra.yaml": "services:\n  web-green:\n    profiles: [never]\n    image: busybox\n",
		}, want: []string{"web-green"}},
		{name: "in a file services are copied from", web: "web", files: map[string]string{
			"compose.yaml": "services:\n  web:\n    extends:\n      file: common.yaml\n      service: base\n",
			"common.yaml":  "services:\n  base:\n    image: busybox\n  web-blue:\n    image: busybox\n",
		}, want: []string{"web-blue"}},
		{name: "names hidden from a text search", web: "web", files: map[string]string{
			"compose.yaml": "x-more: &more\n  \"web\\x2dgreen\":\n    profiles: [never]\n    image: busybox\nservices:\n  <<: *more\n  web:\n    image: busybox\n---\nservices:\n  'web-blue':\n    profiles: [never]\n    image: busybox\n",
		}, want: []string{"web-blue", "web-green"}},
	} {
		dir := t.TempDir()
		for name, content := range tc.files {
			path := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		var got []string
		for _, v := range CheckColoredNames(dir, "compose.yaml", tc.web) {
			if v.Rule != RuleBlueGreen || v.Relaxable {
				t.Errorf("%s: %+v must be a blue_green finding that the relax flag does not waive", tc.name, v)
			}
			got = append(got, v.Service)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}

	// The same finding as for a name the normalized project shows.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte("services:\n  web-green:\n    image: busybox\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := CheckColoredNames(dir, "compose.yaml", "web"); len(got) != 1 || !slices.Contains(CheckBlueGreen(loadProject(t, "bluegreen-violations"), "web"), got[0]) {
		t.Errorf("CheckColoredNames = %v", got)
	}
}
