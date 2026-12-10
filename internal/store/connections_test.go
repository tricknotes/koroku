package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func openFileTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "koroku.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestReadsDoNotWaitForAWrite(t *testing.T) {
	s := openFileTest(t)
	ctx := context.Background()

	// An open transaction holds the one writing connection.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE schema_migrations SET name = name`); err != nil {
		t.Fatal(err)
	}

	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if _, err := s.ListApps(readCtx); err != nil {
		t.Fatalf("a read next to an open write: %v", err)
	}
}

func TestAReadSeesWhatWasJustWritten(t *testing.T) {
	s := openFileTest(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)

	for i := range 20 {
		token := "token-" + string(rune('a'+i))
		sess := Session{TokenHash: token, ID: "id-" + token, GitHubUserID: 1, Login: "octo", CreatedAt: now, ExpiresAt: now.Add(time.Hour), LastSeenAt: now}
		if err := s.CreateSession(ctx, sess); err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
		if _, err := s.GetSession(ctx, token, now); err != nil {
			t.Fatalf("GetSession right after CreateSession (%d): %v", i, err)
		}
	}
}

func TestTheReadingConnectionsCannotWrite(t *testing.T) {
	s := openFileTest(t)
	if s.ro == s.db {
		t.Fatal("a database file has its own reading connections")
	}
	if _, err := s.ro.ExecContext(context.Background(), `UPDATE schema_migrations SET name = name`); err == nil {
		t.Fatal("a write through the reading connections went through")
	}
}
