package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	hostfiles "github.com/tricknotes/koroku/deploy"
	"github.com/tricknotes/koroku/internal/runner"
)

// installHostFilesCommand is "koroku install-host-files": it writes the
// systemd unit and the Caddy files this binary embeds (ARCHITECTURE 10.10).
// koroku upgrade runs it with the new binary.
func installHostFilesCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("install-host-files", flag.ContinueOnError)
	flags.SetOutput(stderr)
	root := flags.String("root", "/", "the directory the host paths are under")
	if err := flags.Parse(args); err != nil {
		return err
	}
	_, err := installHostFiles(ctx, runner.Exec{}, *root, stdout)
	return err
}

// installHostFiles writes the embedded host files that differ from what is
// on the host, and reloads systemd when a unit changed. It returns the host
// paths it changed.
func installHostFiles(ctx context.Context, run runner.Runner, root string, out io.Writer) ([]string, error) {
	var changed []string
	reload := false
	for _, f := range hostfiles.HostFiles {
		content, err := f.Content()
		if err != nil {
			return changed, err
		}
		path := filepath.Join(root, f.Path)
		if current, err := os.ReadFile(path); err == nil && bytes.Equal(current, content) {
			fmt.Fprintf(out, "%s: unchanged\n", f.Path)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return changed, err
		}
		if err := writeFileAtomic(path, content, 0o644); err != nil {
			return changed, fmt.Errorf("write %s: %w", f.Path, err)
		}
		fmt.Fprintf(out, "%s: updated\n", f.Path)
		changed = append(changed, f.Path)
		reload = reload || f.Unit
	}
	if reload {
		if err := run.Run(ctx, runner.Cmd{Name: "systemctl", Args: []string{"daemon-reload"}, Stdout: out, Stderr: out}); err != nil {
			return changed, fmt.Errorf("systemctl daemon-reload: %w", err)
		}
	}
	return changed, nil
}

// writeFileAtomic writes data to path through a temporary file in the same
// directory.
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
