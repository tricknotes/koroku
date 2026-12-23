package routing

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tricknotes/koroku/internal/store"
)

// Changing the page of an app changes a file, never the configuration: a
// load would disturb the other apps (ARCHITECTURE 8.5).
func TestErrorPagesAreFiles(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	app := createApp(t, st, "blog")
	loader := &fakeLoader{}
	router := newRouter(st, loader)
	dir := filepath.Join(t.TempDir(), "pages")
	router.Settings.ErrorPagesDir = dir
	file := filepath.Join(dir, "blog.error.html")

	// Saved before koroku started: the first sync writes it.
	put := func(html string) {
		t.Helper()
		if err := st.PutErrorPage(ctx, store.ErrorPage{AppID: app.ID, HTML: html, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	want := func(html string) {
		t.Helper()
		if got, err := os.ReadFile(file); err != nil || string(got) != html {
			t.Errorf("file = %q, %v; want %q", got, err, html)
		}
	}
	put("one")
	if err := router.ForceSync(ctx); err != nil {
		t.Fatal(err)
	}
	want("one")

	put("two")
	if err := router.SyncErrorPages(ctx); err != nil {
		t.Fatal(err)
	}
	want("two")

	// A file someone removed comes back with the periodic sync.
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := router.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	want("two")
	if loader.count() != 1 {
		t.Errorf("%d loads, want 1", loader.count())
	}

	// The page goes with the app.
	if err := st.DeleteApp(ctx, app.ID); err != nil {
		t.Fatal(err)
	}
	if err := router.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("the page of a deleted app is still there: %v", err)
	}
}

// A directory that cannot be written shows in the status, but the routes
// are loaded all the same.
func TestErrorPagesThatCannotBeWritten(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	loader := &fakeLoader{}
	router := newRouter(st, loader)
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	router.Settings.ErrorPagesDir = blocked
	for range 2 {
		if err := router.Sync(ctx); err != nil {
			t.Fatalf("Sync: %v", err)
		}
		if s := router.Status(); s.LastLoadedAt == nil || !strings.Contains(s.LastError, "error pages") {
			t.Errorf("status = %+v", s)
		}
	}
	if loader.count() != 1 {
		t.Errorf("%d loads, want 1", loader.count())
	}

	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	if err := router.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if s := router.Status(); s.LastError != "" {
		t.Errorf("the error stays after it is over: %+v", s)
	}
}
