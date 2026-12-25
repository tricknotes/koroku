package compose

import (
	"slices"
	"strings"
	"testing"
)

func TestValidLinkName(t *testing.T) {
	for name, want := range map[string]bool{
		"auth": true, "a": true, "log-1": true, strings.Repeat("a", 63): true,
		"": false, "-a": false, "a-": false, "a.b": false, "a_b": false, "Auth": false, strings.Repeat("a", 64): false, "a\n": false,
	} {
		if got := ValidLinkName(name); got != want {
			t.Errorf("ValidLinkName(%q) = %v", name, got)
		}
	}
}

func TestCheckLinks(t *testing.T) {
	calls := func(name string, services ...string) LinkRoles {
		return LinkRoles{WebService: "web", Calls: []LinkCall{{Name: name, Services: services}}}
	}
	calledAs := func(names ...string) LinkRoles { return LinkRoles{WebService: "web", CalledAs: names} }
	for _, tc := range []struct {
		name     string
		services string
		roles    LinkRoles
		want     []string
	}{
		{"no overlap", `"web": {}, "db": {}`, calls("auth", "web"), nil},
		{"a chosen service that is not there", `"web": {}`, calls("auth", "worker"), nil},
		{"container_name", `"web": {"container_name": "blog"}`, calls("auth", "web"), []string{"link_service web"}},
		{"hostname on the target", `"web": {"hostname": "auth.example.com"}`, calledAs("auth"), []string{"link_service web"}},
		{"network_mode", `"job": {"network_mode": "service:web"}, "web": {}`, calls("auth", "job"), []string{"link_service job"}},
		{"settings of a service that is not linked", `"web": {}, "db": {"container_name": "blog-db", "hostname": "db1", "network_mode": "none"}`, calls("auth", "web"), nil},
		{"the name of an own service", `"web": {}, "db": {}`, calls("db", "web"), []string{"link_name db"}},
		{"an own container_name", `"web": {}, "db": {"container_name": "auth"}`, calls("auth", "web"), []string{"link_name db"}},
		{"an own hostname", `"web": {}, "db": {"hostname": "auth"}`, calls("auth", "web"), []string{"link_name db"}},
		{"an own alias", `"web": {}, "db": {"networks": {"default": {"aliases": ["auth"]}, "back": null}}`, calls("auth", "web"), []string{"link_name db"}},
		{"the target's public service", `"web": {}, "db": {}`, calledAs("web"), nil},
		{"the target's public service in a colour", `"web": {}, "web-blue": {}, "web-green": {}`, calledAs("web-blue"), nil},
		{"another service of the target", `"web": {}, "db": {}`, calledAs("db"), []string{"link_name db"}},
		{"called and calling under one name", `"web": {}`, LinkRoles{WebService: "web", CalledAs: []string{"auth"}, Calls: []LinkCall{{Name: "auth", Services: []string{"web"}}}}, []string{"link_name web"}},
		{"called and calling under one name from another service", `"web": {}, "worker": {}`, LinkRoles{WebService: "web", CalledAs: []string{"auth"}, Calls: []LinkCall{{Name: "auth", Services: []string{"worker"}}}}, nil},
	} {
		p, err := ParseProject([]byte(`{"name": "koroku-app", "services": {` + tc.services + `}}`))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		var got []string
		for _, v := range CheckLinks(p, tc.roles) {
			got = append(got, v.Rule+" "+v.Service)
			if v.Relaxable {
				t.Errorf("%s: %s can be waived", tc.name, v)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// No setting lets a Compose file join a link's network by itself.
func TestLinkNetworksAreRefusedEvenRelaxed(t *testing.T) {
	for name, project := range map[string]string{
		"external network": `"services": {"web": {}}, "networks": {"n": {"name": "korokulink_blog_auth", "external": true}}`,
		"own network":      `"services": {"web": {}}, "networks": {"n": {"name": "korokulink_blog_auth"}}`,
		"network_mode":     `"services": {"web": {"network_mode": "korokulink_blog_auth"}}`,
	} {
		p, err := ParseProject([]byte(`{"name": "koroku-app", ` + project + `}`))
		if err != nil {
			t.Fatal(err)
		}
		policy := CheckPolicy(p, PolicyParams{ReleaseDir: "/r", ProjectName: "koroku-app", WebService: "web", WebPort: 80, HostPort: 20000, Relax: true})
		if !slices.ContainsFunc(policy.Violations, func(v Violation) bool { return v.Rule == RuleLinkNetwork }) {
			t.Errorf("%s: %v", name, policy.Violations)
		}
	}
}
