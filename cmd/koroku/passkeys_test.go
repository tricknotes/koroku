package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tricknotes/koroku/internal/store"
)

func TestResetPasskeys(t *testing.T) {
	configPath := runConsoleSetup(t)
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(filepath.Dir(configPath), "data", "koroku.db"))
	if err != nil {
		t.Fatal(err)
	}
	// The running koroku keeps the database open.
	defer func() { _ = st.Close() }()

	run := func(args ...string) (string, error) {
		var stdout, stderr bytes.Buffer
		err := resetPasskeys(ctx, append([]string{"-config", configPath}, args...), &stdout, &stderr)
		return stdout.String(), err
	}
	if _, err := run("octo"); err == nil || !strings.Contains(err.Error(), "nobody has a passkey") {
		t.Errorf("without passkeys: %v", err)
	}

	now := time.Now()
	for i, u := range []struct {
		id    int64
		login string
	}{{42, "octo"}, {42, "octo"}, {7, "dee"}, {8, "Dee"}} {
		key := string(rune('a' + i))
		if err := st.AddPasskey(ctx, store.Passkey{
			ID: key, GitHubUserID: u.id, Login: u.login, Name: key, CredentialID: []byte(key),
			PublicKey: []byte("key"), Algorithm: -7, CreatedAt: now,
		}, 10); err != nil {
			t.Fatal(err)
		}
		if err := st.CreateSession(ctx, store.Session{
			TokenHash: key, ID: key, GitHubUserID: u.id, Login: u.login, CreatedAt: now, ExpiresAt: now.Add(time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct{ args, want string }{
		{"", "is required"},
		{"-id 42 octo", "is required"},
		{"octo dee", "is required"},
		{"nobody", "octo (id 42)"},
		{"-id 9", "no such user"},
		{"dee", "choose one with -id"},
	} {
		if _, err := run(strings.Fields(tc.args)...); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: %v, want %q", tc.args, err, tc.want)
		}
	}
	if users, err := st.PasskeyUsers(ctx); err != nil || len(users) != 3 {
		t.Fatalf("after refusals: %v, %v", users, err)
	}

	out, err := run("OCTO")
	if err != nil || !strings.Contains(out, "Deleted 2 passkey(s) of octo (id 42)") {
		t.Errorf("reset: %q, %v", out, err)
	}
	if _, err := run("-id", "7"); err != nil {
		t.Errorf("reset by id: %v", err)
	}
	users, err := st.PasskeyUsers(ctx)
	if err != nil || len(users) != 1 || users[0].GitHubUserID != 8 {
		t.Errorf("left: %v, %v", users, err)
	}
	sessions, err := st.ListSessions(ctx, store.AllUsers, now)
	if err != nil || len(sessions) != 1 || sessions[0].GitHubUserID != 8 {
		t.Errorf("sessions left: %v, %v", sessions, err)
	}
}
