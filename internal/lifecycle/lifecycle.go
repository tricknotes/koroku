// Package lifecycle records how each koroku process ended and what the
// next start makes of it (ARCHITECTURE 10.11). systemd knows how the
// process ended and tells `koroku record-exit` (ExecStopPost), which leaves
// it in a file next to the database; the next `koroku serve` moves it into
// the list of starts. The file, not the database, holds it in between, so
// that an end caused by a broken database is kept too.
package lifecycle

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tricknotes/koroku/internal/store"
)

// FileName is the file in the data directory that holds the last end.
const FileName = "last-exit.json"

// BootIDPath is where Linux tells the identity of the current boot.
const BootIDPath = "/proc/sys/kernel/random/boot_id"

// ResultRestored is the result koroku restore-system writes: the database
// comes from another host, whose last end is unknown.
const ResultRestored = "restored"

// Exit is how a koroku process ended.
type Exit struct {
	// Result is systemd's SERVICE_RESULT, or ResultRestored.
	Result     string    `json:"result"`
	ExitCode   string    `json:"exit_code"`
	ExitStatus string    `json:"exit_status"`
	At         time.Time `json:"at"`
	BootID     string    `json:"boot_id"`
}

// ExitFromEnv reads what systemd gives ExecStopPost.
func ExitFromEnv(getenv func(string) string, at time.Time, bootID string) Exit {
	return Exit{
		Result:     getenv("SERVICE_RESULT"),
		ExitCode:   getenv("EXIT_CODE"),
		ExitStatus: getenv("EXIT_STATUS"),
		At:         at.UTC(),
		BootID:     bootID,
	}
}

// WriteExit replaces the file in dataDir with e.
func WriteExit(dataDir string, e Exit) error {
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dataDir, FileName+".*")
	if err != nil {
		return fmt.Errorf("record the exit: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("record the exit: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("record the exit: %w", err)
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dataDir, FileName)); err != nil {
		return fmt.Errorf("record the exit: %w", err)
	}
	return nil
}

// ReadExit returns the end recorded in dataDir, or nil when there is none.
// A file that cannot be parsed counts as none.
func ReadExit(dataDir string) (*Exit, error) {
	data, err := os.ReadFile(filepath.Join(dataDir, FileName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the last exit: %w", err)
	}
	var e Exit
	if err := json.Unmarshal(data, &e); err != nil || e.Result == "" {
		return nil, nil
	}
	return &e, nil
}

// RemoveExit removes the file once its end is in the database.
func RemoveExit(dataDir string) error {
	if err := os.Remove(filepath.Join(dataDir, FileName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove the last exit: %w", err)
	}
	return nil
}

// ReadBootID returns the identity of the current boot, or "" where the
// system does not tell it.
func ReadBootID(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// endOfResult maps systemd's SERVICE_RESULT to how the process ended.
func endOfResult(result string) string {
	switch result {
	case "success":
		return store.EndStopped
	case "watchdog":
		return store.EndWatchdog
	case "exit-code", "signal", "core-dump":
		return store.EndCrashed
	case "oom-kill":
		return store.EndOOM
	case "timeout":
		return store.EndTimeout
	case ResultRestored:
		return store.EndRestored
	default:
		// resources, start-limit-hit and future values: it did not stop
		// on purpose.
		return store.EndCrashed
	}
}

// NewStart describes a start from the start before it (nil for the first
// one), the end recorded since (nil when there is none) and the current
// boot.
func NewStart(prev *store.KorokuStart, exit *Exit, bootID, version string, now time.Time) store.KorokuStart {
	st := store.KorokuStart{StartedAt: now, Version: version, BootID: bootID}
	if prev != nil && prev.BootID != "" && bootID != "" {
		st.HostRebooted = prev.BootID != bootID
	}
	switch {
	case exit != nil:
		st.PreviousEnd = endOfResult(exit.Result)
		st.ExitRecorded = true
		st.Result, st.ExitCode, st.ExitStatus = exit.Result, exit.ExitCode, exit.ExitStatus
		if !exit.At.IsZero() {
			at := exit.At
			st.StoppedAt = &at
		}
	case prev == nil:
		st.PreviousEnd = store.EndFirst
	case st.HostRebooted && prev.ExitRecorded:
		// The unit records every end, yet this one left nothing: the
		// host went down before systemd could run ExecStopPost.
		st.PreviousEnd = store.EndHostDown
	default:
		st.PreviousEnd = store.EndUnknown
	}
	return st
}
