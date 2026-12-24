package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func testPasskey(id string, user int64) Passkey {
	return Passkey{
		ID: id, GitHubUserID: user, Login: "octo", Name: "laptop " + id, CredentialID: []byte("cred-" + id),
		PublicKey: []byte("key"), Algorithm: -7, CreatedAt: testNow,
	}
}

func TestPasskeys(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	if has, err := s.HasPasskey(ctx, 42); err != nil || has {
		t.Errorf("HasPasskey before any: %v, %v", has, err)
	}
	for _, p := range []Passkey{testPasskey("a", 42), testPasskey("b", 42), testPasskey("c", 7)} {
		if err := s.AddPasskey(ctx, p, 2); err != nil {
			t.Fatalf("AddPasskey %s: %v", p.ID, err)
		}
	}
	if err := s.AddPasskey(ctx, testPasskey("d", 42), 2); !errors.Is(err, ErrTooManyPasskeys) {
		t.Errorf("over the limit: %v", err)
	}
	taken := testPasskey("e", 7)
	taken.CredentialID = []byte("cred-a")
	if err := s.AddPasskey(ctx, taken, 2); !errors.Is(err, ErrConflict) {
		t.Errorf("a credential of another user: %v", err)
	}
	list, err := s.ListPasskeys(ctx, 42)
	if err != nil || len(list) != 2 || list[0].ID != "a" || string(list[0].CredentialID) != "cred-a" || list[0].LastUsedAt != nil {
		t.Errorf("list = %+v, %v", list, err)
	}
	if err := s.DeletePasskey(ctx, 42, "c"); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleting another user's passkey: %v", err)
	}
	if err := s.DeletePasskey(ctx, 42, "a"); err != nil {
		t.Errorf("DeletePasskey: %v", err)
	}
	if has, err := s.HasPasskey(ctx, 42); err != nil || !has {
		t.Errorf("HasPasskey with one left: %v, %v", has, err)
	}
}

func TestUsePasskey(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	for _, id := range []string{"counting", "synced"} {
		if err := s.AddPasskey(ctx, testPasskey(id, 42), 10); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.CreateSession(ctx, Session{
		TokenHash: "hash", ID: "s", GitHubUserID: 42, CreatedAt: testNow, ExpiresAt: testNow.Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	confirmedAt := func() *time.Time {
		t.Helper()
		sess, err := s.GetSession(ctx, "hash", testNow)
		if err != nil {
			t.Fatal(err)
		}
		return sess.ConfirmedAt
	}
	if at := confirmedAt(); at != nil {
		t.Errorf("a new session is confirmed at %v", at)
	}
	for i, step := range []struct {
		id    string
		count uint32
		want  error
	}{
		{"synced", 0, nil},
		{"synced", 0, nil},
		{"counting", 5, nil},
		{"counting", 5, ErrPasskeyCounter},
		{"counting", 4, ErrPasskeyCounter},
		{"counting", 0, ErrPasskeyCounter},
		{"counting", 6, nil},
		{"gone", 1, ErrNotFound},
	} {
		at := testNow.Add(time.Duration(i+1) * time.Minute)
		before := confirmedAt()
		if err := s.UsePasskey(ctx, step.id, step.count, "hash", at); !errors.Is(err, step.want) {
			t.Fatalf("step %d: %v, want %v", i, err, step.want)
		}
		got := confirmedAt()
		if step.want == nil && (got == nil || !got.Equal(at)) {
			t.Errorf("step %d: confirmed at %v, want %v", i, got, at)
		}
		if step.want != nil && !got.Equal(*before) {
			t.Errorf("step %d: a refused use confirmed the session", i)
		}
	}
	if err := s.UsePasskey(ctx, "counting", 9, "ended session", testNow); !errors.Is(err, ErrNotFound) {
		t.Errorf("an ended session: %v", err)
	}
	list, err := s.ListPasskeys(ctx, 42)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range list {
		if p.ID == "counting" && p.SignCount != 6 {
			t.Errorf("counter = %d, want the last accepted use", p.SignCount)
		}
	}
}

// Removing a member removes its passkeys; losing the last role does not, so
// that a role given back does not come without the protection.
func TestPasskeysOfMembers(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	if err := s.AddMember(ctx, Member{GitHubUserID: 7, Login: "dee", AddedAt: testNow}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddPasskey(ctx, testPasskey("a", 7), 10); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RevokeCredentialsWithoutAccess(ctx, 42); err != nil {
		t.Fatal(err)
	}
	if has, err := s.HasPasskey(ctx, 7); err != nil || !has {
		t.Errorf("after losing the last role: %v, %v", has, err)
	}
	if err := s.DeleteMember(ctx, 7); err != nil {
		t.Fatal(err)
	}
	if has, err := s.HasPasskey(ctx, 7); err != nil || has {
		t.Errorf("after removing the member: %v, %v", has, err)
	}
}
