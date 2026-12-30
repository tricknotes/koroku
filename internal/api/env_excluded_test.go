package api

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestEnvExcludedServicesSetting(t *testing.T) {
	h := newTestServer(t, nil).Handler()
	if app := createApp(t, h, "blog"); app.EnvExcludedServices == nil || len(app.EnvExcludedServices) != 0 {
		t.Errorf("a new app excludes %v", app.EnvExcludedServices)
	}

	rec := request(t, h, http.MethodPatch, "/api/apps/blog", `{"env_excluded_services": ["db", " cache ", "db", ""]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body)
	}
	if got := decode[appJSON](t, rec).EnvExcludedServices; !slices.Equal(got, []string{"cache", "db"}) {
		t.Errorf("env_excluded_services = %v", got)
	}
	if rec := request(t, h, http.MethodGet, "/api/apps/blog/activity", ""); !strings.Contains(rec.Body.String(), "env_excluded_services") {
		t.Errorf("activity: %d %s", rec.Code, rec.Body)
	}

	// Other updates keep it, an empty list clears it.
	rec = request(t, h, http.MethodPatch, "/api/apps/blog", `{"web_port": 8080}`)
	if got := decode[appJSON](t, rec).EnvExcludedServices; len(got) != 2 {
		t.Errorf("after another update: %v", got)
	}
	rec = request(t, h, http.MethodPatch, "/api/apps/blog", `{"env_excluded_services": ["we b"]}`)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "env_excluded_services") {
		t.Errorf("bad name: %d %s", rec.Code, rec.Body)
	}
	rec = request(t, h, http.MethodPatch, "/api/apps/blog", `{"env_excluded_services": []}`)
	if got := decode[appJSON](t, rec).EnvExcludedServices; got == nil || len(got) != 0 {
		t.Errorf("cleared: %v", got)
	}
}
