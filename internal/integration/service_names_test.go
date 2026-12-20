//go:build integration

package integration

import (
	"net/http"
	"testing"
)

// TestServiceNameThatStartsWithADash runs an app with a service whose name
// starts with "-" through the commands that name services one by one: the
// deployments of a blue/green app (the other services are recreated by
// name) and its restart (only the live colour runs). Compose accepts the
// name, and reads it as an option of the command unless "--" comes first.
func TestServiceNameThatStartsWithADash(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	source := newRepo(t, "")
	source.write("compose.yaml", "services:\n"+escapeWeb+
		"  \"-x\":\n    image: busybox:1.37\n    stop_signal: SIGKILL\n    command: [\"sleep\", \"infinity\"]\n")
	slug := e.slug("dash")
	e.createApp(slug, source.url())
	if status := e.call(http.MethodPatch, "/api/apps/"+slug, map[string]any{"blue_green": true}, nil); status != http.StatusOK {
		t.Fatalf("enable blue/green: status %d", status)
	}
	running := func(when string) {
		t.Helper()
		if states := containerStates(t, "koroku-"+slug); states["-x"] != "running" {
			t.Errorf("%s: containers = %v, want -x running", when, states)
		}
	}

	first := e.deploy(slug, map[string]string{"sha": source.commit("v1")})
	if first.Status != "succeeded" {
		t.Fatalf("first deployment %s: %s\n%s", first.Status, first.Error, e.logText(first.ID))
	}
	running("after the first deployment")

	source.write("VERSION", "2\n")
	second := e.deploy(slug, map[string]string{"sha": source.commit("v2")})
	if second.Status != "succeeded" {
		t.Fatalf("second deployment %s: %s\n%s", second.Status, second.Error, e.logText(second.ID))
	}
	running("after the second deployment")

	for _, op := range []string{"restart", "stop", "start"} {
		if status := e.call(http.MethodPost, "/api/apps/"+slug+"/"+op, nil, nil); status >= 300 {
			t.Fatalf("%s: status %d", op, status)
		}
	}
	running("after restart, stop and start")
}
