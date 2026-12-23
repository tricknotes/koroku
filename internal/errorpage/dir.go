package errorpage

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// fileSuffix marks the files WriteDir owns in its directory.
const fileSuffix = ".error.html"

// FileName is the name of the file that holds the page of an app.
func FileName(slug string) string { return slug + fileSuffix }

// WriteDir makes dir hold exactly the given pages (HTML by app slug), for
// Caddy to serve: it creates dir, writes what differs and removes the pages
// that are not listed. Files with other names are left alone. The files are
// readable by every user of the host, as Caddy runs as its own. It goes on
// after a failure and reports every one.
func WriteDir(dir string, pages map[string]string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("error pages: %w", err)
	}
	// Whatever the umask was. A mode that is right is not set again: the
	// directory may belong to someone else who made it so.
	if info, err := os.Stat(dir); err != nil {
		return fmt.Errorf("error pages: %w", err)
	} else if info.Mode().Perm()&0o055 != 0o055 {
		if err := os.Chmod(dir, info.Mode().Perm()|0o055); err != nil {
			return fmt.Errorf("error pages: %w", err)
		}
	}
	var errs []error
	for slug, page := range pages {
		if err := writeFile(dir, FileName(slug), []byte(page)); err != nil {
			errs = append(errs, fmt.Errorf("error page of %s: %w", slug, err))
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		errs = append(errs, fmt.Errorf("error pages: %w", err))
	}
	for _, entry := range entries {
		slug, ours := strings.CutSuffix(entry.Name(), fileSuffix)
		if _, listed := pages[slug]; !ours || listed {
			continue
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Errorf("remove the error page of %s: %w", slug, err))
		}
	}
	return errors.Join(errs...)
}

// writeFile replaces the file in one step, so that nobody is served half a
// page. A file that already has the content is not touched.
func writeFile(dir, name string, content []byte) error {
	path := filepath.Join(dir, name)
	if current, err := os.ReadFile(path); err == nil && bytes.Equal(current, content) {
		return nil
	}
	// The name keeps the suffix, so that one a crash left behind is removed
	// by the next WriteDir. No slug starts with a dot.
	tmp, err := os.CreateTemp(dir, ".*"+fileSuffix)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
