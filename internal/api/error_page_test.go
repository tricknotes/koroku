package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/tricknotes/koroku/internal/store"
)

func TestErrorPage(t *testing.T) {
	f := newRoleFixture(t)
	router := &fakeRouter{}
	f.srv.router = router
	f.srv.cfg.Caddy.Enabled = true
	f.srv.cfg.Caddy.ErrorPagesDir = "/var/lib/koroku-error-pages"
	ctx := context.Background()
	blog := f.app(t, "blog")
	const path = "/api/apps/blog/error-page"
	body := func(html string) string {
		b, _ := json.Marshal(map[string]string{"html": html})
		return string(b)
	}

	got := decode[errorPageJSON](t, f.as[viewerID].do(http.MethodGet, path, "", nil))
	if !got.Available || got.Configured || got.HTML != "" || got.UpdatedAt != nil {
		t.Errorf("without a page: %+v", got)
	}
	if rec := f.owner.do(http.MethodDelete, path, "", originHeader); errorCode(t, rec) != "error_page_not_found" {
		t.Errorf("delete without a page: %d %s", rec.Code, rec.Body)
	}

	// A manager sets it; the same page again is no change.
	const page = "<style>h1 { color: red }</style>\n<h1>Back soon</h1>"
	for range 2 {
		rec := f.as[managerID].do(http.MethodPut, path, body(strings.ReplaceAll(page, "\n", "\r\n")), originHeader)
		if got := decode[errorPageJSON](t, rec); rec.Code != http.StatusOK || !got.Configured || got.HTML != page || got.UpdatedAt == nil {
			t.Fatalf("put: %d %+v", rec.Code, got)
		}
	}
	if router.pages != 2 || router.calls != 0 {
		t.Errorf("published %d times, want 2; %d syncs of the routes, want none", router.pages, router.calls)
	}

	// Below manage it is read only; without a role the app does not exist.
	for _, id := range []int64{viewerID, deployerID} {
		if got := decode[errorPageJSON](t, f.as[id].do(http.MethodGet, path, "", nil)); got.HTML != page {
			t.Errorf("get as %d: %+v", id, got)
		}
		for _, method := range []string{http.MethodPut, http.MethodDelete} {
			if rec := f.as[id].do(method, path, body("x"), originHeader); errorCode(t, rec) != "forbidden_role" {
				t.Errorf("%s as %d: %d %s", method, id, rec.Code, rec.Body)
			}
		}
	}
	if rec := f.as[strangerID].do(http.MethodGet, path, "", nil); rec.Code != http.StatusNotFound {
		t.Errorf("get as a stranger: %d", rec.Code)
	}

	for name, html := range map[string]string{
		"empty": " \n", "NUL": "a\x00b", "too long": strings.Repeat("a", store.MaxErrorPageBytes+1),
	} {
		if rec := f.owner.do(http.MethodPut, path, body(html), originHeader); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if rec := f.owner.do(http.MethodPut, path, body(strings.Repeat("a", store.MaxErrorPageBytes)), originHeader); rec.Code != http.StatusOK {
		t.Errorf("the longest page: %d %s", rec.Code, rec.Body)
	}

	// The change is kept when the file cannot be written, and the answer
	// says that visitors do not see it yet.
	router.pagesErr = errors.New("read-only file system")
	if rec := f.owner.do(http.MethodPut, path, body("<p>new</p>"), originHeader); rec.Code != http.StatusInternalServerError || errorCode(t, rec) != "error_page_not_published" {
		t.Errorf("unwritable: %d %s", rec.Code, rec.Body)
	}
	if saved, err := f.srv.store.GetErrorPage(ctx, blog.ID); err != nil || saved.HTML != "<p>new</p>" {
		t.Errorf("saved = %+v, %v", saved, err)
	}
	router.pagesErr = nil

	rec := f.owner.do(http.MethodDelete, path, "", originHeader)
	if got := decode[errorPageJSON](t, rec); rec.Code != http.StatusOK || got.Configured || got.HTML != "" {
		t.Errorf("delete: %d %+v", rec.Code, got)
	}

	// The record holds sizes, never the page.
	entries, err := f.srv.store.ListActivity(ctx, blog.ID, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	var actions []string
	for _, e := range entries {
		if strings.HasPrefix(e.Action, "error_page.") {
			actions = append(actions, e.Action+" "+string(e.Details))
		}
	}
	want := []string{
		`error_page.removed {}`,
		`error_page.set {"bytes":10,"created":false}`,
		`error_page.set {"bytes":65536,"created":false}`,
		`error_page.set {"bytes":51,"created":true}`,
	}
	if strings.Join(actions, "\n") != strings.Join(want, "\n") {
		t.Errorf("activity = %q, want %q", actions, want)
	}
}

func TestErrorPageWithoutADirectoryForIt(t *testing.T) {
	for name, mutate := range map[string]func(*Server){
		"no Caddy":     func(s *Server) { s.cfg.Caddy.Enabled = false },
		"no directory": func(s *Server) { s.cfg.Caddy.ErrorPagesDir = "" },
	} {
		f := newRoleFixture(t)
		f.srv.cfg.Caddy.Enabled = true
		f.srv.cfg.Caddy.ErrorPagesDir = "/var/lib/koroku-error-pages"
		mutate(f.srv)
		f.app(t, "blog")
		if got := decode[errorPageJSON](t, f.owner.do(http.MethodGet, "/api/apps/blog/error-page", "", nil)); got.Available {
			t.Errorf("%s: %+v", name, got)
		}
		if rec := f.owner.do(http.MethodPut, "/api/apps/blog/error-page", `{"html":"x"}`, originHeader); errorCode(t, rec) != "not_configured" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
}
