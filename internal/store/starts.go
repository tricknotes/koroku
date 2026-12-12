package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// How the koroku process before a start ended (ARCHITECTURE 10.11).
const (
	EndFirst    = "first"
	EndStopped  = "stopped"
	EndWatchdog = "watchdog"
	EndCrashed  = "crashed"
	EndOOM      = "oom"
	EndTimeout  = "timeout"
	EndHostDown = "host_down"
	EndRestored = "restored"
	EndUnknown  = "unknown"
)

// unexpectedEnds are the ends that the console warns about.
var unexpectedEnds = []string{EndWatchdog, EndCrashed, EndOOM, EndTimeout, EndHostDown}

// UnexpectedEnd reports whether koroku did not stop on purpose.
func UnexpectedEnd(end string) bool { return slices.Contains(unexpectedEnds, end) }

// keptStarts is how many starts are kept.
const keptStarts = 100

// KorokuStart is one start of koroku serve.
type KorokuStart struct {
	ID           int64
	StartedAt    time.Time
	Version      string
	BootID       string
	HostRebooted bool
	PreviousEnd  string
	// ExitRecorded says PreviousEnd comes from what systemd reported.
	ExitRecorded bool
	Result       string
	ExitCode     string
	ExitStatus   string
	StoppedAt    *time.Time
}

const startColumns = `id, started_at, version, boot_id, host_rebooted, previous_end, exit_recorded,
	result, exit_code, exit_status, stopped_at`

func scanStart(row interface{ Scan(...any) error }) (KorokuStart, error) {
	var (
		st                 KorokuStart
		started            int64
		rebooted, recorded bool
		stopped            sql.NullInt64
	)
	if err := row.Scan(&st.ID, &started, &st.Version, &st.BootID, &rebooted, &st.PreviousEnd, &recorded,
		&st.Result, &st.ExitCode, &st.ExitStatus, &stopped); err != nil {
		return KorokuStart{}, err
	}
	st.StartedAt, st.HostRebooted, st.ExitRecorded = fromMillis(started), rebooted, recorded
	if stopped.Valid {
		t := fromMillis(stopped.Int64)
		st.StoppedAt = &t
	}
	return st, nil
}

// RecordKorokuStart adds a start and keeps only the newest ones.
func (s *Store) RecordKorokuStart(ctx context.Context, st KorokuStart) error {
	var stopped any
	if st.StoppedAt != nil {
		stopped = toMillis(*st.StoppedAt)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("record the start of koroku: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO koroku_starts (started_at, version, boot_id, host_rebooted, previous_end, exit_recorded,
		   result, exit_code, exit_status, stopped_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		toMillis(st.StartedAt), st.Version, st.BootID, st.HostRebooted, st.PreviousEnd, st.ExitRecorded,
		st.Result, st.ExitCode, st.ExitStatus, stopped); err != nil {
		return fmt.Errorf("record the start of koroku: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM koroku_starts WHERE id NOT IN (SELECT id FROM koroku_starts ORDER BY id DESC LIMIT ?)`,
		keptStarts); err != nil {
		return fmt.Errorf("forget old starts of koroku: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("record the start of koroku: %w", err)
	}
	return nil
}

// ListKorokuStarts returns the newest starts first.
func (s *Store) ListKorokuStarts(ctx context.Context, limit int) ([]KorokuStart, error) {
	rows, err := s.ro.QueryContext(ctx,
		`SELECT `+startColumns+` FROM koroku_starts ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("list the starts of koroku: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []KorokuStart
	for rows.Next() {
		st, err := scanStart(rows)
		if err != nil {
			return nil, fmt.Errorf("list the starts of koroku: %w", err)
		}
		out = append(out, st)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list the starts of koroku: %w", err)
	}
	return out, nil
}

// LatestKorokuStart returns the newest start, or ErrNotFound before the
// first one.
func (s *Store) LatestKorokuStart(ctx context.Context) (KorokuStart, error) {
	st, err := scanStart(s.db.QueryRowContext(ctx,
		`SELECT `+startColumns+` FROM koroku_starts ORDER BY id DESC LIMIT 1`))
	if errors.Is(err, sql.ErrNoRows) {
		return KorokuStart{}, ErrNotFound
	}
	if err != nil {
		return KorokuStart{}, fmt.Errorf("read the last start of koroku: %w", err)
	}
	return st, nil
}

// LatestUnexpectedStart returns the newest start since the given time
// whose previous process did not stop on purpose, or ErrNotFound.
func (s *Store) LatestUnexpectedStart(ctx context.Context, since time.Time) (KorokuStart, error) {
	marks := strings.TrimSuffix(strings.Repeat("?, ", len(unexpectedEnds)), ", ")
	args := []any{toMillis(since)}
	for _, end := range unexpectedEnds {
		args = append(args, end)
	}
	st, err := scanStart(s.ro.QueryRowContext(ctx,
		`SELECT `+startColumns+` FROM koroku_starts
		 WHERE started_at >= ? AND previous_end IN (`+marks+`) ORDER BY id DESC LIMIT 1`, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return KorokuStart{}, ErrNotFound
	}
	if err != nil {
		return KorokuStart{}, fmt.Errorf("read the last unexpected start of koroku: %w", err)
	}
	return st, nil
}
