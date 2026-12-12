package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	hostfiles "github.com/tricknotes/koroku/deploy"
	"github.com/tricknotes/koroku/internal/runner"
)

// install-host-files writes what differs and reloads systemd only when a
// unit changed.
func TestInstallHostFiles(t *testing.T) {
	root := t.TempDir()
	run := &runner.Fake{}
	var out bytes.Buffer
	changed, err := installHostFiles(context.Background(), run, root, &out)
	if err != nil {
		t.Fatal(err)
	}
	if len(changed) != len(hostfiles.HostFiles) || len(run.Calls()) != 1 || run.Calls()[0].String() != "systemctl daemon-reload" {
		t.Fatalf("first install: changed %v, commands %v", changed, run.Calls())
	}
	for _, f := range hostfiles.HostFiles {
		info, err := os.Stat(filepath.Join(root, f.Path))
		if err != nil || info.Mode().Perm() != 0o644 {
			t.Errorf("%s: %v, %v", f.Path, info, err)
		}
	}

	// Nothing differs: nothing is written or reloaded.
	run.Reset()
	if changed, err = installHostFiles(context.Background(), run, root, &out); err != nil || len(changed) != 0 || len(run.Calls()) != 0 {
		t.Fatalf("second install: changed %v, commands %v, %v", changed, run.Calls(), err)
	}

	// Only the file outside systemd differs: no reload.
	initial := filepath.Join(root, "/etc/caddy/koroku-initial.json")
	if err := os.WriteFile(initial, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err = installHostFiles(context.Background(), run, root, &out); err != nil || !slices.Equal(changed, []string{"/etc/caddy/koroku-initial.json"}) || len(run.Calls()) != 0 {
		t.Fatalf("third install: changed %v, commands %v, %v", changed, run.Calls(), err)
	}
}

// The embedded files are the ones provision.sh installs from deploy/.
func TestHostFilesMatchTheDeployDirectory(t *testing.T) {
	for _, f := range hostfiles.HostFiles {
		embedded, err := f.Content()
		if err != nil {
			t.Fatal(err)
		}
		onDisk, err := os.ReadFile(filepath.Join("..", "..", "deploy", f.Name))
		if err != nil || !bytes.Equal(embedded, onDisk) {
			t.Errorf("%s differs from deploy/%s: %v", f.Name, f.Name, err)
		}
	}
	script, err := os.ReadFile(filepath.Join("..", "..", "deploy", "provision.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range hostfiles.HostFiles {
		if !bytes.Contains(script, []byte(f.Path)) && !bytes.Contains(script, []byte(filepath.Base(f.Path))) {
			t.Errorf("provision.sh does not install %s", f.Path)
		}
	}
}
