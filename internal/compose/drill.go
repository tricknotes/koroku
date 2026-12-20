package compose

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// A restore drill (ARCHITECTURE 10.12) loads a dump into a throwaway
// Compose project built from one service of the app's current release. The
// project shares nothing with production: every setting is copied from an
// allow list, every volume is new, and its only network is internal.

// DrillNetwork is the only network of a drill project.
const DrillNetwork = "drill"

// DrillProjectPrefix starts the name of every drill project, and with it
// the names of the project's containers.
const DrillProjectPrefix = "korokudrill-"

// DrillLabel marks the containers and volumes of a drill project with the
// drill's name.
const DrillLabel = "dev.koroku.drill"

// drillServiceKeys are the settings copied from the service. Anything else
// (ports, network_mode, privileged, cap_add, devices, extra_hosts,
// volumes_from, depends_on, ...) stays behind: a setting that is not
// copied cannot reach the host or another app.
var drillServiceKeys = []string{
	"image", "entrypoint", "command", "environment", "user", "working_dir", "healthcheck",
	"shm_size", "tmpfs", "stop_signal", "stop_grace_period", "ulimits", "sysctls",
}

// ErrDrillUnsupported is matched by the error of DrillProject for a service
// that cannot run in a drill project: it reads secrets or configs, which
// are files defined outside the service.
var ErrDrillUnsupported = errors.New("the service cannot run in a drill project")

// DrillLimits bound the resources of the drill container.
type DrillLimits struct {
	// CPUs is the number of CPUs (docker --cpus).
	CPUs float64
	// MemoryBytes is the memory limit; swap is not allowed beyond it.
	MemoryBytes int64
	// Pids is the process limit. Default 512.
	Pids int
}

// DrillSpec is a drill project ready to start.
type DrillSpec struct {
	// File is the Compose file, as JSON. It holds the resolved environment
	// of the service and must be written with mode 0600 and never logged.
	File []byte
	// Service is the name of the service in the file.
	Service string
	// Healthcheck is true when the service has a healthcheck, so that
	// `up --wait` waits until it is healthy.
	Healthcheck bool
	// Volumes are the names of the new volumes, in the order of the
	// service's mounts.
	Volumes []string
}

// DrillProject builds the drill project of one service of a release.
// project is the merged, resolved configuration of the release
// (`docker compose config --format json`), service the name of the service
// in it, releaseDir the directory the release runs from, and label the
// value of DrillLabel on the service and its volumes.
//
// Mounts are rewritten: named volumes and anything that is not a read-only
// bind mount from inside the release directory become new volumes of the
// drill project; tmpfs mounts stay. A read-only bind mount from inside the
// release (a configuration file) is kept, with symlinks resolved, so that
// it cannot lead out of the release.
func DrillProject(project Project, service, releaseDir, label string, lim DrillLimits) (DrillSpec, error) {
	svc, ok := project.Services[service]
	if !ok {
		return DrillSpec{}, fmt.Errorf("the release has no service %q", service)
	}
	if svc.Image == "" {
		return DrillSpec{}, fmt.Errorf("service %s has no image", service)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(svc.Raw, &raw); err != nil {
		return DrillSpec{}, errors.New("the configuration of the service is not the expected JSON")
	}
	for _, key := range []string{"secrets", "configs"} {
		if v, ok := raw[key]; ok && !isEmptyJSON(v) {
			return DrillSpec{}, fmt.Errorf("%w: service %s uses %s", ErrDrillUnsupported, service, key)
		}
	}
	if lim.Pids == 0 {
		lim.Pids = 512
	}
	if lim.CPUs <= 0 || lim.MemoryBytes <= 0 {
		return DrillSpec{}, errors.New("drill limits need CPUs and memory")
	}

	out := map[string]any{}
	for _, key := range drillServiceKeys {
		if v, ok := raw[key]; ok {
			out[key] = v
		}
	}

	var rawMounts []json.RawMessage
	if v, ok := raw["volumes"]; ok {
		if err := json.Unmarshal(v, &rawMounts); err != nil {
			return DrillSpec{}, errors.New("the volumes of the service are not the expected JSON")
		}
	}
	release, err := filepath.EvalSymlinks(releaseDir)
	if err != nil {
		return DrillSpec{}, fmt.Errorf("resolve the release directory: %w", err)
	}
	spec := DrillSpec{Service: service}
	mounts := make([]any, 0, len(svc.Volumes))
	for i, m := range svc.Volumes {
		switch {
		case m.Type == "tmpfs" && i < len(rawMounts):
			mounts = append(mounts, rawMounts[i])
		case m.Type == "bind" && m.ReadOnly && insideDir(m.Source, release):
			resolved, _ := filepath.EvalSymlinks(m.Source)
			mounts = append(mounts, map[string]any{"type": "bind", "source": resolved, "target": m.Target, "read_only": true})
		case m.Target != "":
			name := fmt.Sprintf("drill_%d", len(spec.Volumes))
			spec.Volumes = append(spec.Volumes, name)
			mounts = append(mounts, map[string]any{"type": "volume", "source": name, "target": m.Target})
		default:
			return DrillSpec{}, fmt.Errorf("%w: a mount of service %s has no target", ErrDrillUnsupported, service)
		}
	}
	if len(mounts) > 0 {
		out["volumes"] = mounts
	}
	out["networks"] = map[string]any{DrillNetwork: map[string]any{}}
	out["cpus"] = lim.CPUs
	out["mem_limit"] = lim.MemoryBytes
	out["memswap_limit"] = lim.MemoryBytes
	out["pids_limit"] = lim.Pids
	out["restart"] = "no"
	out["pull_policy"] = "never"
	out["labels"] = map[string]string{DrillLabel: label}

	volumes := map[string]any{}
	for _, name := range spec.Volumes {
		volumes[name] = map[string]any{"labels": map[string]string{DrillLabel: label}}
	}
	file := map[string]any{
		"services": map[string]any{service: out},
		"networks": map[string]any{DrillNetwork: map[string]any{"internal": true}},
	}
	if len(volumes) > 0 {
		file["volumes"] = volumes
	}
	data, err := json.Marshal(file)
	if err != nil {
		return DrillSpec{}, fmt.Errorf("encode the drill project: %w", err)
	}
	spec.File = data
	spec.Healthcheck = hasHealthcheck(raw["healthcheck"])
	return spec, nil
}

// insideDir reports whether path, with symlinks resolved, is dir or below
// it. A path that does not exist is not inside: Docker would create it.
func insideDir(path, dir string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	if _, err := os.Lstat(resolved); err != nil {
		return false
	}
	rel, err := filepath.Rel(dir, resolved)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func hasHealthcheck(raw json.RawMessage) bool {
	if isEmptyJSON(raw) {
		return false
	}
	var hc struct {
		Disable bool     `json:"disable"`
		Test    []string `json:"test"`
	}
	if err := json.Unmarshal(raw, &hc); err != nil {
		return false
	}
	return !hc.Disable && len(hc.Test) > 0 && !slices.Equal(hc.Test, []string{"NONE"})
}

func isEmptyJSON(v json.RawMessage) bool {
	s := strings.TrimSpace(string(v))
	return s == "" || s == "null" || s == "[]" || s == "{}"
}
