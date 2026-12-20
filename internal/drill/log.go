package drill

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/tricknotes/koroku/internal/secrets"
)

// Step keys of a drill log. Headlines have the form of the deploy log
// (ARCHITECTURE 9.1): ==> <RFC 3339 time> <key> <title>.
const (
	stepCheck  = "check"
	stepVolume = "volume"
	stepDump   = "dump"
	stepDone   = "done"
	stepFailed = "failed"
)

// maxLogBytes bounds the log of one drill.
const maxLogBytes = 10 << 20

// drillLog appends to the log file of one drill, masked line by line.
type drillLog struct {
	mu     sync.Mutex
	file   *os.File
	capped *capped
	masker *secrets.Masker
	lines  *secrets.LineWriter
	now    func() time.Time
}

func openLog(path string, masker *secrets.Masker, now func() time.Time) (*drillLog, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create the drill log directory: %w", err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open the drill log: %w", err)
	}
	c := &capped{dst: f, remaining: maxLogBytes}
	return &drillLog{file: f, capped: c, masker: masker, lines: secrets.NewLineWriter(c, masker), now: now}, nil
}

// Step writes a headline.
func (l *drillLog) Step(key, format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	_ = l.lines.Flush()
	_, _ = fmt.Fprintf(l.lines, "==> %s %s %s\n", l.now().UTC().Format(time.RFC3339), key, fmt.Sprintf(format, args...))
}

// Printf writes one line.
func (l *drillLog) Printf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	_ = l.lines.Flush()
	_, _ = fmt.Fprintf(l.lines, format+"\n", args...)
}

// Writer returns a destination for command output: every masked line goes
// into the log after "<name> | ".
func (l *drillLog) Writer(name string) *secrets.LineWriter {
	return secrets.NewLineWriter(prefixed{l: l, prefix: name + " | "}, l.masker)
}

// Close flushes and closes the file.
func (l *drillLog) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	_ = l.lines.Flush()
	_ = l.file.Close()
}

type prefixed struct {
	l      *drillLog
	prefix string
}

func (p prefixed) Write(b []byte) (int, error) {
	p.l.mu.Lock()
	defer p.l.mu.Unlock()
	if _, err := io.WriteString(p.l.capped, p.prefix+string(b)); err != nil {
		return 0, err
	}
	return len(b), nil
}

// capped drops what goes beyond its limit.
type capped struct {
	dst       io.Writer
	remaining int64
}

func (c *capped) Write(p []byte) (int, error) {
	if c.remaining <= 0 {
		return len(p), nil
	}
	n := min(int64(len(p)), c.remaining)
	c.remaining -= n
	if _, err := c.dst.Write(p[:n]); err != nil {
		return 0, err
	}
	return len(p), nil
}
