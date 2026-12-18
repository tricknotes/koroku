package caddy

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
)

// rotatedAccessLog matches what follows the slug in the name of a rotated
// access log: -<time>-<reason>.log, with .gz once it is compressed, as in
// shop-2026-01-02T03-04-05.678-size.log.gz. Caddy's rotation
// (https://github.com/DeRuina/timberjack#how-rotation-works) adds a counter
// to the reason when two rotations share a time; the library Caddy used
// before named the files without a reason
// (https://github.com/natefinch/lumberjack#type-logger).
//
// The time comes right after the slug and has letters and a dot that no
// slug has, so the files of "shop-staging" never match for "shop".
var rotatedAccessLog = regexp.MustCompile(`^-\d{4}-\d{2}-\d{2}T\d{2}-\d{2}-\d{2}\.\d{3}(-[a-z]+(_\d+)?)?\.log(\.gz)?$`)

// DiscardAccessLog frees the disk that the access log of slug holds in dir:
// it empties the log and removes the files Caddy rotated it into. It is for
// an app that is gone: Caddy only removes old rotated files while the
// logger of the file is in its configuration.
//
// The log itself is emptied, not removed. Caddy up to 2.11.9 keeps the file
// open after its logger left the configuration, and writes on into that
// open file when a logger of the same file name comes back: the access log
// of an app created again under the slug would go to a removed file. The
// cleanup that Caddy registers for an unloaded configuration, which closes
// the log writers, does not run there; a Caddy with
// https://github.com/caddyserver/caddy/commit/48bf07591af0e8ef9cd3f5b50f3a4d8f5e5ae517
// closes the file and opens the emptied one to append, so emptying suits
// both.
//
// Where Caddy kept the file open and has rotated it, it no longer appends
// but keeps its own position, so what it writes after this lands behind a
// hole. The hole takes no disk; readers of the log have to expect NUL
// bytes.
func DiscardAccessLog(dir, slug string) error {
	if dir == "" {
		return nil
	}
	var errs []error
	if err := os.Truncate(filepath.Join(dir, slug+".log"), 0); err != nil && !errors.Is(err, fs.ErrNotExist) {
		errs = append(errs, fmt.Errorf("empty access log: %w", err))
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		errs = append(errs, fmt.Errorf("list access logs: %w", err))
	}
	prefix := len(slug)
	for _, entry := range entries {
		name := entry.Name()
		if len(name) <= prefix || name[:prefix] != slug || !rotatedAccessLog.MatchString(name[prefix:]) || !entry.Type().IsRegular() {
			continue
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Errorf("remove rotated access log: %w", err))
		}
	}
	return errors.Join(errs...)
}
