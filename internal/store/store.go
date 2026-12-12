// Package store is the SQLite persistence layer. The database is the single
// source of truth: Caddy configuration and Compose overrides are derived from it.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite" // registers the cgo-free "sqlite" driver
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// ErrNotFound is returned when a requested row does not exist.
var ErrNotFound = errors.New("not found")

// Store wraps the SQLite database.
type Store struct {
	// db is the one connection that writes. A single writer needs no
	// retries on a locked database, and it keeps an in-memory database
	// alive for the lifetime of the store.
	db *sql.DB
	// ro is where plain reads go: several connections that cannot write,
	// so that a read does not queue behind a write or another read. WAL
	// lets them run next to the writer, and each sees everything committed
	// before it began. It is db itself for a store that has one connection
	// (in memory, read-only).
	ro *sql.DB
}

// readConnections is how many reads run at once. A screen of the console
// asks for half a dozen things at the same time.
const readConnections = 4

// Open opens (creating if needed) the database at path and applies pending
// migrations. Use ":memory:" for an in-memory database in tests.
func Open(ctx context.Context, path string) (*Store, error) {
	dsn := "file::memory:"
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("create database directory: %w", err)
		}
		dsn = "file:" + (&url.URL{Path: path}).EscapedPath()
	}
	query := url.Values{}
	query.Add("_pragma", "busy_timeout(5000)")
	query.Add("_pragma", "foreign_keys(ON)")
	if path != ":memory:" {
		query.Add("_pragma", "journal_mode(WAL)")
		query.Add("_pragma", "synchronous(NORMAL)")
	}
	db, err := sql.Open("sqlite", dsn+"?"+query.Encode())
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, ro: db}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	if path == ":memory:" {
		// Every connection to an in-memory database would be a database of
		// its own, so only a file gets the reading connections.
		return s, nil
	}
	// The database holds session hashes and encrypted secrets. SQLite
	// creates it with the process umask; make it private regardless of how
	// the directory above is set up. The -wal and -shm files inherit the
	// mode of the main file.
	if err := os.Chmod(path, 0o600); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("restrict database permissions: %w", err)
	}
	reading := url.Values{}
	reading.Add("_pragma", "busy_timeout(5000)")
	reading.Add("_pragma", "query_only(ON)")
	ro, err := sql.Open("sqlite", dsn+"?"+reading.Encode())
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("open database for reading: %w", err)
	}
	ro.SetMaxOpenConns(readConnections)
	s.ro = ro
	return s, nil
}

// OpenReadOnly opens the existing database at path without writing to it:
// no migrations are applied. It is for commands run next to a running
// koroku (`koroku run`). A database whose schema is not the one of this
// binary is refused, since its queries would not match the tables.
func OpenReadOnly(ctx context.Context, path string) (*Store, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	query := url.Values{}
	query.Add("mode", "ro")
	query.Add("_pragma", "busy_timeout(5000)")
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath()+"?"+query.Encode())
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, ro: db}
	migrations, err := loadMigrations()
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	want := 0
	if n := len(migrations); n > 0 {
		want = migrations[n-1].version
	}
	got, err := s.SchemaVersion(ctx)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	if got != want {
		_ = db.Close()
		return nil, fmt.Errorf("the database schema is version %d but this binary expects %d: "+
			"restart koroku so that it runs the same version", got, want)
	}
	return s, nil
}

// Close releases the database.
func (s *Store) Close() error {
	var err error
	if s.ro != s.db {
		err = s.ro.Close()
	}
	return errors.Join(err, s.db.Close())
}

// Ping reads from the database through a reading connection. The writing
// connection is left out: a long write would hold it up, and the loops that
// write show when it is stuck (ARCHITECTURE 10.11).
func (s *Store) Ping(ctx context.Context) error {
	var one int
	if err := s.ro.QueryRowContext(ctx, "SELECT 1").Scan(&one); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}
	return nil
}

// DB exposes the underlying handle for callers that need raw access (backup).
func (s *Store) DB() *sql.DB { return s.db }

type migration struct {
	version int
	name    string
	sql     string
}

func loadMigrations() ([]migration, error) {
	entries, err := fs.ReadDir(migrationFiles, "migrations")
	if err != nil {
		return nil, fmt.Errorf("list migrations: %w", err)
	}
	var out []migration
	seen := map[int]string{}
	for _, e := range entries {
		name := e.Name()
		prefix, _, ok := strings.Cut(name, "_")
		if !ok {
			return nil, fmt.Errorf("migration %q: name must be <version>_<title>.sql", name)
		}
		version, err := strconv.Atoi(prefix)
		if err != nil || version <= 0 {
			return nil, fmt.Errorf("migration %q: invalid version prefix", name)
		}
		if other, dup := seen[version]; dup {
			return nil, fmt.Errorf("migrations %q and %q share version %d", other, name, version)
		}
		seen[version] = name
		body, err := fs.ReadFile(migrationFiles, "migrations/"+name)
		if err != nil {
			return nil, fmt.Errorf("read migration %q: %w", name, err)
		}
		out = append(out, migration{version: version, name: name, sql: string(body)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].version < out[j].version })
	return out, nil
}

func (s *Store) migrate(ctx context.Context) error {
	migrations, err := loadMigrations()
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version    INTEGER PRIMARY KEY,
		name       TEXT    NOT NULL,
		applied_at INTEGER NOT NULL
	)`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}
	applied := map[int]bool{}
	rows, err := s.ro.QueryContext(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return fmt.Errorf("read schema_migrations: %w", err)
	}
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			_ = rows.Close()
			return fmt.Errorf("read schema_migrations: %w", err)
		}
		applied[v] = true
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("read schema_migrations: %w", err)
	}
	for _, m := range migrations {
		if applied[m.version] {
			continue
		}
		if err := s.applyMigration(ctx, m); err != nil {
			return fmt.Errorf("apply migration %s: %w", m.name, err)
		}
	}
	return nil
}

func (s *Store) applyMigration(ctx context.Context, m migration) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, m.sql); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)`,
		m.version, m.name, toMillis(time.Now())); err != nil {
		return err
	}
	return tx.Commit()
}

// SchemaVersion returns the highest applied migration version.
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	var v sql.NullInt64
	if err := s.ro.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_migrations`).Scan(&v); err != nil {
		return 0, fmt.Errorf("read schema version: %w", err)
	}
	return int(v.Int64), nil
}

func toMillis(t time.Time) int64 { return t.UnixMilli() }

func fromMillis(ms int64) time.Time { return time.UnixMilli(ms).UTC() }

func fromNullMillis(v sql.NullInt64) *time.Time {
	if !v.Valid {
		return nil
	}
	t := fromMillis(v.Int64)
	return &t
}

// VacuumInto writes a consistent copy of the database to destPath, which
// must not exist yet. It is how the database is backed up while koroku runs.
func (s *Store) VacuumInto(ctx context.Context, destPath string) error {
	if _, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, destPath); err != nil {
		return fmt.Errorf("vacuum into %s: %w", destPath, err)
	}
	return nil
}
