package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tricknotes/koroku/internal/compose"
	"github.com/tricknotes/koroku/internal/deploy"
	"github.com/tricknotes/koroku/internal/store"
)

// fakeLinks keeps the links in the store only.
type fakeLinks struct {
	store *store.Store
	err   error
	calls int
}

func (f *fakeLinks) CreateLink(ctx context.Context, app, target store.App, name string, services []string) (store.Link, error) {
	f.calls++
	if f.err != nil {
		return store.Link{}, f.err
	}
	return f.store.CreateLink(ctx, store.Link{AppID: app.ID, Name: name, TargetID: target.ID, Services: services}, time.Unix(1, 0))
}

func (f *fakeLinks) DeleteLink(ctx context.Context, app store.App, id int64) (store.Link, error) {
	l, err := f.store.GetLink(ctx, app.ID, id)
	if err != nil {
		return l, err
	}
	if err := f.store.DeleteLink(ctx, app.ID, id); err != nil {
		return l, err
	}
	return l, f.err
}

func (f *fakeLinks) LinkStates(_ context.Context, links []store.Link) map[int64]string {
	out := map[int64]string{}
	for _, l := range links {
		out[l.ID] = deploy.LinkConnected
	}
	return out
}

func newLinkFixture(t *testing.T) (*roleFixture, *fakeLinks) {
	t.Helper()
	links := &fakeLinks{}
	f := newRoleFixture(t, func(o *Options) { links.store = o.Store; o.Links = links })
	return f, links
}

func TestLinksAPI(t *testing.T) {
	f, links := newLinkFixture(t)
	links.store = f.srv.store
	const path = "/api/apps/blog/links"

	rec := f.owner.do(http.MethodPost, path, `{"name":"store","app":"shop"}`, originHeader)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	got := decode[linksJSON](t, rec)
	if len(got.Calls) != 1 || len(got.CalledBy) != 0 {
		t.Fatalf("links = %+v", got)
	}
	call := got.Calls[0]
	if call.Name != "store" || call.URL != "http://store:3000" || call.State != deploy.LinkConnected || !slices.Equal(call.Services, []string{"web"}) ||
		call.App == nil || *call.App != (pairedAppJSON{Slug: "shop", Environment: "production"}) {
		t.Errorf("link = %+v", call)
	}
	back := decode[linksJSON](t, f.owner.do(http.MethodGet, "/api/apps/shop/links", "", nil))
	if len(back.Calls) != 0 || len(back.CalledBy) != 1 || back.CalledBy[0].App.Slug != "blog" || back.CalledBy[0].URL != "" {
		t.Errorf("links of the target = %+v", back)
	}

	// A member with a role on one end does not learn about the other.
	for member, path := range map[int64]string{viewerID: "/api/apps/blog/links", strangerID: "/api/apps/shop/links"} {
		rec := f.as[member].do(http.MethodGet, path, "", nil)
		other := map[int64]string{viewerID: "shop", strangerID: "blog"}[member]
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), other) || !strings.Contains(rec.Body.String(), `"app":null`) {
			t.Errorf("%s as a member: %d %s", path, rec.Code, rec.Body)
		}
	}
	if rec := f.as[strangerID].do(http.MethodGet, "/api/apps/shop/links", "", nil); strings.Contains(rec.Body.String(), `"web"`) {
		t.Errorf("the services of the hidden app are shown: %s", rec.Body)
	}

	// Neither does the activity name the other app.
	for slug, other := range map[string]string{"blog": "shop", "shop": "blog"} {
		entries, err := f.srv.store.ListActivity(context.Background(), f.app(t, slug).ID, 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(entries, func(a store.Activity) bool { return a.Action == actLinkAdded })
		if i < 0 {
			t.Fatalf("%s: no entry in %+v", slug, entries)
		}
		if data, _ := json.Marshal(entries[i]); strings.Contains(string(data), other) {
			t.Errorf("%s: the entry names %s: %s", slug, other, data)
		}
	}

	// Requests over a link do not wake the target, so it may not sleep.
	f.srv.cfg.Caddy.Enabled, f.srv.cfg.Caddy.AccessLogDir = true, "/var/log/caddy"
	if rec := f.owner.do(http.MethodPatch, "/api/apps/shop", `{"idle_sleep":true}`, originHeader); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "linked to this app") {
		t.Errorf("idle sleep of a target: %d %s", rec.Code, rec.Body)
	}
	if rec := f.owner.do(http.MethodPatch, "/api/apps/blog", `{"idle_sleep":true}`, originHeader); rec.Code != http.StatusOK {
		t.Errorf("idle sleep of a caller: %d %s", rec.Code, rec.Body)
	}

	id := strconv.FormatInt(call.ID, 10)
	if rec := f.owner.do(http.MethodDelete, "/api/apps/shop/links/"+id, "", originHeader); rec.Code != http.StatusNotFound {
		t.Errorf("delete through the target: %d %s", rec.Code, rec.Body)
	}
	rec = f.owner.do(http.MethodDelete, path+"/"+id, "", originHeader)
	if rec.Code != http.StatusOK || len(decode[linksJSON](t, rec).Calls) != 0 {
		t.Errorf("delete: %d %s", rec.Code, rec.Body)
	}
	if rec := f.owner.do(http.MethodDelete, path+"/"+id, "", originHeader); rec.Code != http.StatusNotFound || errorCode(t, rec) != "link_not_found" {
		t.Errorf("delete again: %d %s", rec.Code, rec.Body)
	}
}

func TestLinkInputIsChecked(t *testing.T) {
	f, links := newLinkFixture(t)
	links.store = f.srv.store
	const path = "/api/apps/blog/links"
	for body, field := range map[string]string{
		`{"name":"a.b","app":"shop"}`:                         "name",
		`{"name":"store","app":"gone"}`:                       "app",
		`{"name":"store","app":"blog"}`:                       "app",
		`{"name":"store","app":"shop","services":["--help"]}`: "services",
	} {
		rec := f.owner.do(http.MethodPost, path, body, originHeader)
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"`+field+`":`) {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if links.calls != 0 {
		t.Errorf("%d invalid links reached the engine", links.calls)
	}
	for _, tc := range []struct {
		err  error
		want string
	}{
		{store.ErrLinkNameTaken, `"name":`},
		{store.ErrLinkTargetSleeps, `"app":`},
		{&deploy.LinkServicesError{Missing: []string{"worker"}}, `"services":`},
		{&deploy.LinkRefusedError{Slug: "shop", Violations: []compose.Violation{{Rule: compose.RuleLinkName, Service: "db"}}}, `"link_refused"`},
	} {
		links.err = tc.err
		if rec := f.owner.do(http.MethodPost, path, `{"name":"store","app":"shop"}`, originHeader); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("%v: %d %s", tc.err, rec.Code, rec.Body)
		}
	}

	// A link that is gone from the database but not from Docker is told.
	links.err = nil
	rec := f.owner.do(http.MethodPost, path, `{"name":"store","app":"shop"}`, originHeader)
	id := strconv.FormatInt(decode[linksJSON](t, rec).Calls[0].ID, 10)
	links.err = &deploy.LinkNotCutError{Err: errors.New("busy")}
	if rec := f.owner.do(http.MethodDelete, path+"/"+id, "", originHeader); rec.Code != http.StatusInternalServerError || errorCode(t, rec) != "link_not_cut" {
		t.Errorf("not cut: %d %s", rec.Code, rec.Body)
	}

	// Making a link needs a recent login; cutting one does not.
	links.err = nil
	rec = f.owner.do(http.MethodPost, path, `{"name":"store","app":"shop"}`, originHeader)
	id = strconv.FormatInt(decode[linksJSON](t, rec).Calls[0].ID, 10)
	f.clk.Advance(2 * time.Hour)
	if rec := f.owner.do(http.MethodPost, path, `{"name":"other","app":"shop"}`, originHeader); rec.Code != http.StatusForbidden || errorCode(t, rec) != "reauth_required" {
		t.Errorf("create after the window: %d %s", rec.Code, rec.Body)
	}
	if rec := f.owner.do(http.MethodDelete, path+"/"+id, "", originHeader); rec.Code != http.StatusOK {
		t.Errorf("delete after the window: %d %s", rec.Code, rec.Body)
	}
}
