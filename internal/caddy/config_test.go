package caddy

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tricknotes/koroku/internal/errorpage"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata/caddy")

const goldenDir = "../../testdata/caddy"

func baseInput() Input {
	return Input{
		ConsoleHost:     "console.dev.example.com",
		ConsoleUpstream: "127.0.0.1:8080",
	}
}

func goldenInputs() map[string]Input {
	minimal := baseInput()

	apps := baseInput()
	apps.ACMECA = "https://acme-staging-v02.api.letsencrypt.org/directory"
	apps.ACMEEmail = "admin@example.com"
	apps.AccessLogDir = "/var/log/caddy/apps"
	apps.Apps = []App{
		{Slug: "blog", HostPort: 20001, Hostnames: []string{"blog.dev.example.com"}},
		{Slug: "shop-staging", HostPort: 20002, Hostnames: []string{"shop-staging.dev.example.com", "staging.example.org"}},
		{Slug: "shop", HostPort: 20003, Hostnames: []string{"shop.dev.example.com"}},
	}

	primary := baseInput()
	primary.AccessLogDir = "/var/log/caddy/apps"
	primary.Apps = []App{
		{
			Slug:      "shop",
			HostPort:  20003,
			Hostnames: []string{"shop.dev.example.com", "example.org", "www.example.org"},
			Primary:   "www.example.org",
		},
		// A primary with nothing else to redirect is served like any other app.
		{Slug: "solo", HostPort: 20004, Hostnames: []string{"solo.dev.example.com"}, Primary: "solo.dev.example.com"},
	}

	stopped := baseInput()
	stopped.AdminListen = "127.0.0.1:2020"
	stopped.Apps = []App{
		{Slug: "blog", HostPort: 20001, Hostnames: []string{"blog.dev.example.com"}},
		{
			Slug:      "shop",
			HostPort:  20003,
			Hostnames: []string{"shop.dev.example.com", "www.example.org"},
			Primary:   "www.example.org",
			Stopped:   true,
		},
	}

	// Apps with error pages of their own (ARCHITECTURE 8.5).
	errorPages := baseInput()
	errorPages.AccessLogDir = "/var/log/caddy/apps"
	errorPages.ErrorPagesDir = "/var/lib/koroku-error-pages"
	errorPages.Apps = []App{
		{Slug: "blog", HostPort: 20001, Hostnames: []string{"blog.dev.example.com", "www.example.org"}},
		{Slug: "shop-staging", HostPort: 20002, Hostnames: []string{"shop-staging.dev.example.com"}, Protected: true, NoIndex: true, Stopped: true},
	}

	// Local development: loopback only, certificates from Caddy's own CA.
	local := baseInput()
	local.ConsoleHost = "console.dev.localhost"
	local.ListenIP = "127.0.0.1"
	local.InternalCA = true
	local.ACMECA = "https://acme-staging-v02.api.letsencrypt.org/directory" // ignored
	local.Apps = []App{{Slug: "blog", HostPort: 20001, Hostnames: []string{"blog.dev.localhost"}}}

	// Access protection (ARCHITECTURE 8.3): a protected staging app with a
	// custom domain and exempt paths, a protected production app, an
	// unprotected staging app and a stopped protected one.
	protected := baseInput()
	protected.AccessLogDir = "/var/log/caddy/apps"
	protected.Apps = []App{
		{
			Slug:        "shop-staging",
			HostPort:    20002,
			Hostnames:   []string{"shop-staging.dev.example.com", "staging.example.org", "www.staging.example.org"},
			Primary:     "staging.example.org",
			Protected:   true,
			ExemptPaths: []string{"/webhooks/", "/api/callback", "/webhooks/"},
			NoIndex:     true,
		},
		{Slug: "shop", HostPort: 20003, Hostnames: []string{"shop.dev.example.com"}, Protected: true},
		{Slug: "demo", HostPort: 20004, Hostnames: []string{"demo.dev.example.com"}, NoIndex: true},
		{Slug: "paused", HostPort: 20005, Hostnames: []string{"paused.dev.example.com"}, Protected: true, NoIndex: true, Stopped: true},
	}

	// Sleeping apps (ARCHITECTURE 8.4): one public with a primary domain,
	// one protected with exempt paths, one awake, and one both stopped and
	// sleeping (stopped wins).
	sleeping := baseInput()
	sleeping.AccessLogDir = "/var/log/caddy/apps"
	sleeping.Apps = []App{
		{
			Slug:      "blog",
			HostPort:  20001,
			Hostnames: []string{"blog.dev.example.com", "example.org", "www.example.org"},
			Primary:   "www.example.org",
			Sleeping:  true,
		},
		{
			Slug:        "shop-staging",
			HostPort:    20002,
			Hostnames:   []string{"shop-staging.dev.example.com"},
			Protected:   true,
			ExemptPaths: []string{"/webhooks/"},
			NoIndex:     true,
			Sleeping:    true,
		},
		{Slug: "shop", HostPort: 20003, Hostnames: []string{"shop.dev.example.com"}},
		{Slug: "paused", HostPort: 20004, Hostnames: []string{"paused.dev.example.com"}, Stopped: true, Sleeping: true},
	}

	return map[string]Input{
		"error_pages":      errorPages,
		"sleeping":         sleeping,
		"protected":        protected,
		"local":            local,
		"minimal":          minimal,
		"apps":             apps,
		"primary_redirect": primary,
		"stopped":          stopped,
	}
}

func TestGenerateGolden(t *testing.T) {
	for name, in := range goldenInputs() {
		t.Run(name, func(t *testing.T) {
			got, err := Generate(in)
			if err != nil {
				t.Fatalf("Generate: %v", err)
			}
			path := filepath.Join(goldenDir, name+".json")
			if *update {
				if err := os.MkdirAll(goldenDir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, got, 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read golden file (run the test with -update to create it): %v", err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("output differs from %s (run the test with -update after reviewing the change)\n--- got ---\n%s", path, got)
			}
		})
	}
}

func TestGenerateIsIndependentOfInputOrder(t *testing.T) {
	in := goldenInputs()["primary_redirect"]
	in.Apps = append(in.Apps, App{Slug: "blog", HostPort: 20001, Hostnames: []string{"blog.dev.example.com", "blog.example.net"}})
	want, err := Generate(in)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}

	shuffled := in
	shuffled.Apps = slices.Clone(in.Apps)
	slices.Reverse(shuffled.Apps)
	for i := range shuffled.Apps {
		shuffled.Apps[i].Hostnames = slices.Clone(shuffled.Apps[i].Hostnames)
		slices.Reverse(shuffled.Apps[i].Hostnames)
	}
	snapshot := slices.Clone(shuffled.Apps)
	firstHostnames := slices.Clone(shuffled.Apps[0].Hostnames)

	got, err := Generate(shuffled)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("output depends on the input order\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
	if !reflect.DeepEqual(shuffled.Apps, snapshot) || !slices.Equal(shuffled.Apps[0].Hostnames, firstHostnames) {
		t.Error("Generate modified its input")
	}
}

func TestGenerateNormalizesCase(t *testing.T) {
	lower := baseInput()
	lower.Apps = []App{{Slug: "blog", HostPort: 20001, Hostnames: []string{"blog.dev.example.com", "example.org"}, Primary: "example.org"}}
	upper := baseInput()
	upper.ConsoleHost = "Console.Dev.Example.COM"
	upper.Apps = []App{{Slug: "blog", HostPort: 20001, Hostnames: []string{"Blog.dev.example.com", "EXAMPLE.org"}, Primary: "Example.Org"}}

	want, err := Generate(lower)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	got, err := Generate(upper)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("hostnames were not lowercased:\n%s", got)
	}
}

// decoded mirrors the parts of the generated configuration the tests inspect.
type decoded struct {
	Admin struct {
		Listen string `json:"listen"`
	} `json:"admin"`
	Apps struct {
		HTTP struct {
			Servers map[string]struct {
				Listen []string `json:"listen"`
				Routes []struct {
					Match []struct {
						Host []string `json:"host"`
					} `json:"match"`
					Handle []struct {
						Handler    string `json:"handler"`
						StatusCode int    `json:"status_code"`
					} `json:"handle"`
					Terminal bool `json:"terminal"`
				} `json:"routes"`
			} `json:"servers"`
		} `json:"http"`
	} `json:"apps"`
}

// Only requests for a hostname in the input may be proxied or get a
// certificate: Caddy manages certificates for exactly the names found in host
// matchers, so every proxying route must be bound to known hostnames and the
// only route without a matcher must be the final 404.
func TestGenerateServesOnlyKnownHosts(t *testing.T) {
	for name, in := range goldenInputs() {
		t.Run(name, func(t *testing.T) {
			out, err := Generate(in)
			if err != nil {
				t.Fatalf("Generate: %v", err)
			}
			var cfg decoded
			if err := json.Unmarshal(out, &cfg); err != nil {
				t.Fatalf("output is not valid JSON: %v", err)
			}

			want := []string{in.ConsoleHost}
			for _, app := range in.Apps {
				want = append(want, app.Hostnames...)
			}
			slices.Sort(want)

			https := cfg.Apps.HTTP.Servers["https"]
			if !slices.Equal(https.Listen, []string{in.ListenIP + ":443"}) {
				t.Errorf("https listen = %v", https.Listen)
			}
			var got []string
			for i, route := range https.Routes {
				// The route that adds fields to the access log answers
				// nothing; it is checked by TestGenerateAccessLogFields.
				if i == 0 && len(route.Handle) > 0 && route.Handle[0].Handler == "log_append" {
					continue
				}
				last := i == len(https.Routes)-1
				if last {
					if len(route.Match) != 0 || len(route.Handle) != 1 || route.Handle[0].StatusCode != 404 {
						t.Errorf("the last route must be the catch-all 404: %+v", route)
					}
					continue
				}
				if len(route.Match) != 1 || len(route.Match[0].Host) == 0 {
					t.Errorf("route %d has no host matcher: %+v", i, route)
					continue
				}
				if !route.Terminal {
					t.Errorf("route %d is not terminal", i)
				}
				got = append(got, route.Match[0].Host...)
			}
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Errorf("matched hosts = %v, want %v", got, want)
			}

			plain := cfg.Apps.HTTP.Servers["http"]
			if !slices.Equal(plain.Listen, []string{in.ListenIP + ":80"}) {
				t.Errorf("http listen = %v", plain.Listen)
			}
			if len(plain.Routes) != 1 || len(plain.Routes[0].Match) != 0 || plain.Routes[0].Handle[0].StatusCode != 404 {
				t.Errorf("the http server must only hold the catch-all 404: %+v", plain.Routes)
			}
			if len(cfg.Apps.HTTP.Servers) != 2 {
				t.Errorf("unexpected servers: %v", cfg.Apps.HTTP.Servers)
			}
		})
	}
}

// Caddy routes log entries to a log by logger name prefix. The access log of
// one app must not swallow the entries of another app whose slug merely
// starts with the same characters (shop / shop-staging).
func TestGenerateAccessLoggersArePrefixFree(t *testing.T) {
	in := baseInput()
	in.AccessLogDir = "/var/log/caddy/apps"
	in.Apps = []App{
		{Slug: "shop", HostPort: 20001, Hostnames: []string{"shop.dev.example.com"}},
		{Slug: "shop-staging", HostPort: 20002, Hostnames: []string{"shop-staging.dev.example.com"}},
		{Slug: "shop2", HostPort: 20003, Hostnames: []string{"shop2.dev.example.com"}},
	}
	out, err := Generate(in)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	var cfg struct {
		Logging struct {
			Logs map[string]struct {
				Include []string `json:"include"`
				Writer  struct {
					Filename string `json:"filename"`
				} `json:"writer"`
			} `json:"logs"`
		} `json:"logging"`
	}
	if err := json.Unmarshal(out, &cfg); err != nil {
		t.Fatal(err)
	}
	var loggers []string
	for name, log := range cfg.Logging.Logs {
		if name == "default" {
			continue
		}
		if len(log.Include) != 1 {
			t.Fatalf("log %s: include = %v", name, log.Include)
		}
		loggers = append(loggers, log.Include[0])
	}
	if len(loggers) != len(in.Apps) {
		t.Fatalf("loggers = %v", loggers)
	}
	for _, a := range loggers {
		for _, b := range loggers {
			if a != b && strings.HasPrefix(a, b) {
				t.Errorf("logger %q would also be written to the log of %q", a, b)
			}
		}
	}
	if got := cfg.Logging.Logs["access-shop-staging"].Writer.Filename; got != "/var/log/caddy/apps/shop-staging.log" {
		t.Errorf("filename = %q", got)
	}
}

// The access log holds no headers: they are what a client can make large,
// and they carry cookies and credentials. The User-Agent and the Location
// are added as fields of their own for the requests to app hostnames, and
// what a client chooses is cut.
func TestGenerateAccessLogFields(t *testing.T) {
	type config struct {
		Apps struct {
			HTTP struct {
				Servers map[string]struct {
					Routes []struct {
						Match []struct {
							Host []string `json:"host"`
						} `json:"match"`
						Handle []struct {
							Handler string `json:"handler"`
							Key     string `json:"key"`
							Value   string `json:"value"`
						} `json:"handle"`
						Terminal bool `json:"terminal"`
					} `json:"routes"`
				} `json:"servers"`
			} `json:"http"`
		} `json:"apps"`
		Logging struct {
			Logs map[string]struct {
				Encoder struct {
					Format string `json:"format"`
					Wrap   struct {
						Format string `json:"format"`
					} `json:"wrap"`
					Fields map[string]struct {
						Filter string `json:"filter"`
						Regexp string `json:"regexp"`
						Value  string `json:"value"`
					} `json:"fields"`
				} `json:"encoder"`
			} `json:"logs"`
		} `json:"logging"`
	}
	for name, in := range goldenInputs() {
		t.Run(name, func(t *testing.T) {
			out, err := Generate(in)
			if err != nil {
				t.Fatalf("Generate: %v", err)
			}
			var cfg config
			if err := json.Unmarshal(out, &cfg); err != nil {
				t.Fatal(err)
			}
			first := cfg.Apps.HTTP.Servers["https"].Routes[0]
			adds := len(first.Handle) > 0 && first.Handle[0].Handler == "log_append"
			if in.AccessLogDir == "" {
				if adds || len(cfg.Logging.Logs) != 0 {
					t.Fatalf("access log settings without an access log: %s", out)
				}
				return
			}
			if !adds {
				t.Fatalf("the first route does not add the access log fields: %+v", first)
			}
			var hosts []string
			for _, app := range in.Apps {
				hosts = append(hosts, app.Hostnames...)
			}
			slices.Sort(hosts)
			if len(first.Match) != 1 || !slices.Equal(first.Match[0].Host, hosts) || first.Terminal {
				t.Errorf("the route must match the app hostnames %v and go on: %+v", hosts, first)
			}
			added := map[string]string{}
			for _, h := range first.Handle {
				if h.Handler != "log_append" {
					t.Errorf("unexpected handler %q", h.Handler)
				}
				added[h.Key] = h.Value
			}
			wantAdded := map[string]string{
				"user_agent": "{http.request.header.User-Agent}",
				"location":   "{http.response.header.Location}",
			}
			if !reflect.DeepEqual(added, wantAdded) {
				t.Errorf("added fields = %v, want %v", added, wantAdded)
			}

			for _, app := range in.Apps {
				enc := cfg.Logging.Logs["access-"+app.Slug].Encoder
				if enc.Format != "filter" || enc.Wrap.Format != "json" {
					t.Fatalf("%s: encoder = %+v", app.Slug, enc)
				}
				for _, field := range []string{"request>headers", "request>tls", "resp_headers"} {
					if enc.Fields[field].Filter != "delete" {
						t.Errorf("%s: %s is not deleted", app.Slug, field)
					}
				}
				for field, max := range map[string]int{
					"request>method": 32, "request>host": 300, "request>uri": 1000,
					"user_agent": 200, "location": 500, "error": 300,
				} {
					f := enc.Fields[field]
					if f.Filter != "regexp" {
						t.Errorf("%s: %s is not cut", app.Slug, field)
						continue
					}
					// Caddy compiles the expression with Go's regexp package
					// and replaces with ReplaceAllString.
					re, err := regexp.Compile(f.Regexp)
					if err != nil {
						t.Errorf("%s: %s: %v", app.Slug, field, err)
						continue
					}
					full := strings.Repeat("a", max-1) + "~"
					for in, want := range map[string]string{
						"":                                  "",
						"/posts?q=a%20b#[x]":                "/posts?q=a%20b#[x]",
						full:                                full,
						full + "b":                          full + "...",
						full + "\xff":                       full + "...",
						full + "\n" + full:                  full + "...",
						"/a\xffb":                           "/a...",
						"/caf\u00e9/" + full:                "/caf...",
						`say "hi"`:                          "say ...",
						`C:\path`:                           "C:...",
						"\x00\x01":                          "...",
						strings.Repeat("\xff", 5000) + full: "...",
					} {
						got := re.ReplaceAllString(in, f.Value)
						if got != want {
							t.Errorf("%s: %s: %d bytes were turned into %q", app.Slug, field, len(in), got)
						}
						// Every kept character takes one byte in JSON.
						if enc, _ := json.Marshal(got); len(enc) != len(got)+2 || len(got) > max+3 {
							t.Errorf("%s: %s: the cut value takes %d bytes in JSON", app.Slug, field, len(enc))
						}
					}
				}
			}
		})
	}
}

// Nothing in the body of an error page may reach Caddy as a placeholder:
// {env.*} and {file.*} would put its environment or a file into the page.
func TestLiteralBody(t *testing.T) {
	for in, want := range map[string]string{
		"plain":             "plain",
		"a { color: red }":  `a \{ color: red \}`,
		"{env.SECRET}":      `\{env.SECRET\}`,
		"{{file./etc/x}}":   `\{\{file./etc/x\}\}`,
		`\{env.SECRET\}`:    `\\{env.SECRET\\}`,
		"{http.error.id} {": `\{http.error.id\} \{`,
	} {
		if got := literalBody(in); got != want {
			t.Errorf("literalBody(%q) = %q, want %q", in, got, want)
		}
	}
	for _, page := range []errorpage.Page{errorpage.Stopped, errorpage.NotResponding} {
		rest := strings.NewReplacer(`\{`, "", `\}`, "").Replace(literalBody(page.HTML()))
		if strings.ContainsAny(rest, "{}") {
			t.Errorf("%s: the body has unescaped braces", page.Title)
		}
	}
}

func TestGenerateAdminListen(t *testing.T) {
	for _, tc := range []struct{ listen, want string }{
		{"", DefaultAdminListen},
		{"127.0.0.1:2020", "127.0.0.1:2020"},
		{"[::1]:2019", "[::1]:2019"},
		{"localhost:2019", "localhost:2019"},
	} {
		in := baseInput()
		in.AdminListen = tc.listen
		out, err := Generate(in)
		if err != nil {
			t.Fatalf("Generate(%q): %v", tc.listen, err)
		}
		var cfg decoded
		if err := json.Unmarshal(out, &cfg); err != nil {
			t.Fatal(err)
		}
		if cfg.Admin.Listen != tc.want {
			t.Errorf("admin listen = %q, want %q", cfg.Admin.Listen, tc.want)
		}
	}
}

func TestGenerateRejectsInvalid(t *testing.T) {
	app := func(mutate func(*App)) Input {
		in := baseInput()
		a := App{Slug: "blog", HostPort: 20001, Hostnames: []string{"blog.dev.example.com"}}
		mutate(&a)
		in.Apps = []App{a}
		return in
	}
	two := func(a, b App) Input {
		in := baseInput()
		in.Apps = []App{a, b}
		return in
	}
	with := func(mutate func(*Input)) Input {
		in := baseInput()
		mutate(&in)
		return in
	}

	cases := map[string]struct {
		in   Input
		want string
	}{
		"missing console host":     {with(func(in *Input) { in.ConsoleHost = "" }), "console host is required"},
		"console host with port":   {with(func(in *Input) { in.ConsoleHost = "console.dev.example.com:443" }), "console host"},
		"missing console upstream": {with(func(in *Input) { in.ConsoleUpstream = "" }), "console upstream is required"},
		"console upstream no port": {with(func(in *Input) { in.ConsoleUpstream = "127.0.0.1" }), "must be host:port"},
		"console upstream port":    {with(func(in *Input) { in.ConsoleUpstream = "127.0.0.1:99999" }), "invalid port"},
		"public admin listen":      {with(func(in *Input) { in.AdminListen = "0.0.0.0:2019" }), "must be a loopback address"},
		"admin listen all ifaces":  {with(func(in *Input) { in.AdminListen = ":2019" }), "admin listen"},
		"listen IP not an IP":      {with(func(in *Input) { in.ListenIP = "localhost" }), "listen IP"},
		"ACME CA not a URL":        {with(func(in *Input) { in.ACMECA = "acme-staging" }), "must be an http(s) URL"},
		"ACME email":               {with(func(in *Input) { in.ACMEEmail = "nobody" }), "ACME email"},
		"relative error pages dir": {with(func(in *Input) { in.ErrorPagesDir = "pages" }), "must be an absolute path"},
		"error pages placeholder":  {with(func(in *Input) { in.ErrorPagesDir = "/srv/{env.HOME}" }), "without placeholders"},
		"relative access log dir":  {with(func(in *Input) { in.AccessLogDir = "logs" }), "must be an absolute path"},
		"empty slug":               {app(func(a *App) { a.Slug = "" }), "slug is required"},
		"slug with a dot":          {app(func(a *App) { a.Slug = "my.app" }), "slug must be a lowercase DNS label"},
		"slug with a path":         {app(func(a *App) { a.Slug = "../etc" }), "slug must be a lowercase DNS label"},
		"uppercase slug":           {app(func(a *App) { a.Slug = "Blog" }), "slug must be a lowercase DNS label"},
		"port zero":                {app(func(a *App) { a.HostPort = 0 }), "host port 0 is out of range"},
		"port too large":           {app(func(a *App) { a.HostPort = 70000 }), "host port 70000 is out of range"},
		"no hostnames":             {app(func(a *App) { a.Hostnames = nil }), "at least one hostname is required"},
		"empty hostname":           {app(func(a *App) { a.Hostnames = []string{""} }), "fully qualified hostname"},
		"wildcard hostname":        {app(func(a *App) { a.Hostnames = []string{"*.example.org"} }), `invalid label "*"`},
		"hostname with a port":     {app(func(a *App) { a.Hostnames = []string{"example.org:8443"} }), "invalid label"},
		"hostname placeholder":     {app(func(a *App) { a.Hostnames = []string{"{http.request.host}.example.org"} }), "invalid label"},
		"hostname trailing dot":    {app(func(a *App) { a.Hostnames = []string{"example.org."} }), "invalid label"},
		"single label hostname":    {app(func(a *App) { a.Hostnames = []string{"localhost"} }), "fully qualified hostname"},
		"IP address hostname":      {app(func(a *App) { a.Hostnames = []string{"203.0.113.10"} }), "not an IP address"},
		"duplicate within an app":  {app(func(a *App) { a.Hostnames = []string{"example.org", "EXAMPLE.org"} }), `hostname "example.org" is already served by app "blog"`},
		"hostname is the console":  {app(func(a *App) { a.Hostnames = []string{"console.dev.example.com"} }), "is already served by the console"},
		"primary not a hostname":   {app(func(a *App) { a.Primary = "www.example.org" }), `primary "www.example.org" is not one of its hostnames`},
		"exempt path placeholder":  {app(func(a *App) { a.Protected, a.ExemptPaths = true, []string{"/{http.request.uri}"} }), "exempt path"},
		"exempt path wildcard":     {app(func(a *App) { a.Protected, a.ExemptPaths = true, []string{"/hooks/*"} }), "exempt path"},
		"duplicate slug": {
			two(
				App{Slug: "blog", HostPort: 20001, Hostnames: []string{"blog.dev.example.com"}},
				App{Slug: "blog", HostPort: 20002, Hostnames: []string{"blog2.dev.example.com"}},
			),
			"duplicate slug",
		},
		"duplicate port": {
			two(
				App{Slug: "blog", HostPort: 20001, Hostnames: []string{"blog.dev.example.com"}},
				App{Slug: "shop", HostPort: 20001, Hostnames: []string{"shop.dev.example.com"}},
			),
			`host port 20001 is already used by app "blog"`,
		},
		"duplicate hostname across apps": {
			two(
				App{Slug: "blog", HostPort: 20001, Hostnames: []string{"blog.dev.example.com", "example.org"}},
				App{Slug: "shop", HostPort: 20002, Hostnames: []string{"shop.dev.example.com", "example.org"}},
			),
			`app "shop": hostname "example.org" is already served by app "blog"`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			out, err := Generate(tc.in)
			if err == nil {
				t.Fatalf("expected an error, got:\n%s", out)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not contain %q", err, tc.want)
			}
		})
	}
}

func TestGenerateReportsAllProblems(t *testing.T) {
	in := Input{Apps: []App{{Slug: "blog"}}}
	_, err := Generate(in)
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, want := range []string{"console host is required", "console upstream is required", "host port 0 is out of range", "at least one hostname is required"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}

func TestCheckExemptPath(t *testing.T) {
	for _, p := range []string{"/webhooks/", "/api/callback", "/.well-known/acme", "/hooks/v1@x:y+z~a_b-c"} {
		if err := CheckExemptPath(p); err != nil {
			t.Errorf("CheckExemptPath(%q) = %v, want nil", p, err)
		}
	}
	for p, want := range map[string]string{
		"":                             "must start with /",
		"webhooks/":                    "must start with /",
		"/":                            "turn the protection off",
		"/.koroku/auth/":               "/.koroku",
		"/.KOROKU":                     "/.koroku",
		"//evil":                       "//",
		"/a/../b":                      ". or ..",
		"/a/./b":                       ". or ..",
		"/hooks/*":                     `"*"`,
		"/a%2e":                        `"%"`,
		"/{x}":                         `"{"`,
		"/a b":                         `" "`,
		"/a?b":                         `"?"`,
		`/a\b`:                         `"\\"`,
		"/" + strings.Repeat("a", 200): "200 characters",
	} {
		err := CheckExemptPath(p)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("CheckExemptPath(%q) = %v, want an error containing %q", p, err, want)
		}
	}
}

type testRoute struct {
	Match    []map[string]json.RawMessage `json:"match"`
	Handle   []map[string]json.RawMessage `json:"handle"`
	Terminal bool                         `json:"terminal"`
}

func compactJSON(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func handlerNames(r testRoute) []string {
	var names []string
	for _, h := range r.Handle {
		var name string
		_ = json.Unmarshal(h["handler"], &name)
		names = append(names, name)
	}
	return names
}

// A protected app's route must keep koroku's paths away from the app, check
// everything else except the exempt prefixes, and strip the gate cookie.
// This follows the structure rather than the golden bytes.
func TestGenerateProtectedRoutes(t *testing.T) {
	out, err := Generate(goldenInputs()["protected"])
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	var cfg struct {
		Apps struct {
			HTTP struct {
				Servers map[string]struct {
					Routes []testRoute `json:"routes"`
				} `json:"servers"`
			} `json:"http"`
		} `json:"apps"`
	}
	if err := json.Unmarshal(out, &cfg); err != nil {
		t.Fatal(err)
	}
	find := func(host string) testRoute {
		t.Helper()
		for _, r := range cfg.Apps.HTTP.Servers["https"].Routes {
			// The route that answers is terminal; the one that adds the
			// access log fields is not.
			if r.Terminal && len(r.Match) == 1 && strings.Contains(string(r.Match[0]["host"]), `"`+host+`"`) {
				return r
			}
		}
		t.Fatalf("no route for %s", host)
		return testRoute{}
	}

	// The redirect of the non-primary names comes before the gate.
	if got := handlerNames(find("www.staging.example.org")); !slices.Equal(got, []string{"static_response"}) {
		t.Errorf("redirect route handlers = %v", got)
	}
	served := find("staging.example.org")
	if got := handlerNames(served); !slices.Equal(got, []string{"headers", "subroute"}) {
		t.Fatalf("protected staging handlers = %v", got)
	}
	var sub []testRoute
	if err := json.Unmarshal(served.Handle[1]["routes"], &sub); err != nil {
		t.Fatal(err)
	}
	if len(sub) != 4 {
		t.Fatalf("subroutes = %d", len(sub))
	}
	if m := compactJSON(t, sub[0].Match[0]["path"]); m != `["/.koroku/auth/*"]` || !sub[0].Terminal {
		t.Errorf("first subroute must send /.koroku/auth/ to koroku: %s", m)
	}
	if m := compactJSON(t, sub[1].Match[0]["path"]); m != `["/.koroku","/.koroku/*"]` || !sub[1].Terminal {
		t.Errorf("second subroute must refuse the rest of /.koroku: %s", m)
	}
	if h := compactJSON(t, sub[0].Handle[0]["headers"]); h != `{"request":{"delete":["X-Koroku-Wake"]}}` {
		t.Errorf("the login endpoints must not pass a client's wake header on: %s", h)
	}
	var exempt []map[string]json.RawMessage
	if err := json.Unmarshal(sub[2].Match[0]["not"], &exempt); err != nil || len(exempt) != 1 || len(exempt[0]) != 2 {
		t.Fatalf("forward_auth must skip one matcher set of two matchers: %s", sub[2].Match[0]["not"])
	}
	if m := compactJSON(t, exempt[0]["path"]); m != `["/api/callback*","/webhooks/*"]` {
		t.Errorf("forward_auth must skip exactly the exempt prefixes: %s", m)
	}
	var expr string
	if err := json.Unmarshal(exempt[0]["expression"], &expr); err != nil {
		t.Fatal(err)
	}
	wantExpr := `{http.request.orig_uri}.matches(r'^(?:/api/callback|/webhooks/)') && ` +
		`!{http.request.orig_uri}.matches(r'` + ambiguousRawPath + `')`
	if expr != wantExpr {
		t.Errorf("the exemption must look at the request target as sent:\n got %s\nwant %s", expr, wantExpr)
	}
	if h := compactJSON(t, sub[2].Handle[0]["headers"]); !strings.Contains(h, `"delete":["X-Koroku-Wake"]`) {
		t.Errorf("the gate check must not pass a client's wake header on: %s", h)
	}
	if sub[2].Terminal {
		t.Error("the check must fall through to the app on success")
	}
	if got := handlerNames(sub[3]); !slices.Equal(got, []string{"headers", "reverse_proxy"}) || len(sub[3].Match) != 0 {
		t.Errorf("last subroute = %v", got)
	}

	// Production: protected without noindex. Public staging: noindex only.
	// Stopped: the 503 page, not the gate.
	if got := handlerNames(find("shop.dev.example.com")); !slices.Equal(got, []string{"subroute"}) {
		t.Errorf("protected production handlers = %v", got)
	}
	if got := handlerNames(find("demo.dev.example.com")); !slices.Equal(got, []string{"headers", "reverse_proxy"}) {
		t.Errorf("public staging handlers = %v", got)
	}
	if got := handlerNames(find("paused.dev.example.com")); !slices.Equal(got, []string{"headers", "error"}) {
		t.Errorf("stopped protected handlers = %v", got)
	}
}

// A sleeping app keeps everything in front of it (the redirect to the
// primary hostname, the gate) and only its upstream becomes koroku, told
// which app the request is for.
func TestGenerateSleepingRoutes(t *testing.T) {
	out, err := Generate(goldenInputs()["sleeping"])
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	var cfg struct {
		Apps struct {
			HTTP struct {
				Servers map[string]struct {
					Routes []testRoute `json:"routes"`
				} `json:"servers"`
			} `json:"http"`
		} `json:"apps"`
	}
	if err := json.Unmarshal(out, &cfg); err != nil {
		t.Fatal(err)
	}
	find := func(host string) testRoute {
		t.Helper()
		for _, r := range cfg.Apps.HTTP.Servers["https"].Routes {
			// The route that answers is terminal; the one that adds the
			// access log fields is not.
			if r.Terminal && len(r.Match) == 1 && strings.Contains(string(r.Match[0]["host"]), `"`+host+`"`) {
				return r
			}
		}
		t.Fatalf("no route for %s", host)
		return testRoute{}
	}
	wake := func(t *testing.T, h map[string]json.RawMessage, slug string) {
		t.Helper()
		if got := compactJSON(t, h["upstreams"]); got != `[{"dial":"127.0.0.1:8080"}]` {
			t.Errorf("upstreams = %s, want koroku", got)
		}
		if got := compactJSON(t, h["headers"]); got != `{"request":{"set":{"X-Koroku-Wake":["`+slug+`"]}}}` {
			t.Errorf("headers = %s", got)
		}
		if got := compactJSON(t, h["flush_interval"]); got != `-1` {
			t.Errorf("flush_interval = %s", got)
		}
	}

	if got := handlerNames(find("blog.dev.example.com")); !slices.Equal(got, []string{"static_response"}) {
		t.Errorf("the redirect of a sleeping app must stay: %v", got)
	}
	served := find("www.example.org")
	if got := handlerNames(served); !slices.Equal(got, []string{"reverse_proxy"}) {
		t.Fatalf("sleeping public handlers = %v", got)
	}
	wake(t, served.Handle[0], "blog")

	protected := find("shop-staging.dev.example.com")
	if got := handlerNames(protected); !slices.Equal(got, []string{"headers", "subroute"}) {
		t.Fatalf("sleeping protected handlers = %v", got)
	}
	var sub []testRoute
	if err := json.Unmarshal(protected.Handle[1]["routes"], &sub); err != nil {
		t.Fatal(err)
	}
	if len(sub) != 4 {
		t.Fatalf("subroutes = %d", len(sub))
	}
	// The gate check still runs first; only what passes it is forwarded.
	if got := compactJSON(t, sub[2].Handle[0]["rewrite"]); !strings.Contains(got, GateCheckPath) {
		t.Errorf("the gate check must stay in front: %s", got)
	}
	if got := handlerNames(sub[3]); !slices.Equal(got, []string{"headers", "reverse_proxy"}) {
		t.Fatalf("last subroute = %v", got)
	}
	wake(t, sub[3].Handle[1], "shop-staging")

	if got := compactJSON(t, find("shop.dev.example.com").Handle[0]["upstreams"]); got != `[{"dial":"127.0.0.1:20003"}]` {
		t.Errorf("an awake app goes to its port: %s", got)
	}
	if got := handlerNames(find("paused.dev.example.com")); !slices.Equal(got, []string{"error"}) {
		t.Errorf("a stopped app answers the 503 page even when marked sleeping: %v", got)
	}
}

// The two regular expressions of the exemption, as the expression matcher
// applies them to the request target the client sent: only the plain
// spelling of a path under an exempt prefix skips the gate.
func TestExemptRawURI(t *testing.T) {
	prefix := regexp.MustCompile(exemptRawPrefix([]string{"/api/v1.0/callback", "/webhooks/"}))
	ambiguous := regexp.MustCompile(ambiguousRawPath)
	for uri, want := range map[string]bool{
		"/webhooks/":                             true,
		"/webhooks/github":                       true,
		"/webhooks/v1.2/..a/b..c/.well-known/x.": true,
		"/webhooks/x%20y/%E3%81%82":              true,
		"/webhooks/x?next=https%3A%2F%2Fexample.com%2F..%2F&dir=a//../b%5C": true,
		"/webhooks/x?":           true,
		"/api/v1.0/callback":     true,
		"/api/v1.0/callback-two": true,

		// Not the configured spelling of the prefix.
		"/webhooks":                             false,
		"/WEBHOOKS/x":                           false,
		"/Webhooks/x":                           false,
		"/%77ebhooks/x":                         false,
		"/webhooks%2Fx":                         false,
		"/api/v1x0/callback":                    false,
		"/admin/../webhooks/x":                  false,
		"/admin/..%2Fwebhooks/x":                false,
		"//webhooks/x":                          false,
		"https://example.com/webhooks/x":        false,
		"/secret?/webhooks/":                    false,
		"/{http.request.uri.query}/x?/webhooks": false,
		// Ambiguous after the prefix.
		"/webhooks/../admin":       false,
		"/webhooks/..":             false,
		"/webhooks/..?a=1":         false,
		"/webhooks/.":              false,
		"/webhooks/./x":            false,
		"/webhooks//x":             false,
		"/webhooks/x//":            false,
		"/webhooks/%2e%2e/admin":   false,
		"/webhooks/%2E%2E/admin":   false,
		"/webhooks/.%2e/admin":     false,
		"/webhooks/x%2e":           false,
		"/webhooks/..%2fadmin":     false,
		"/webhooks/..%2Fadmin":     false,
		"/webhooks/a%2Fb":          false,
		"/webhooks/..%5cadmin":     false,
		"/webhooks/a%5Cb":          false,
		`/webhooks/..\admin`:       false,
		"/webhooks/..;/admin":      false,
		"/webhooks/..;x=1/admin":   false,
		"/webhooks/.;/admin":       false,
		"/webhooks/x/..;":          false,
		"/webhooks/x/%2e%2e?a=b":   false,
		"/webhooks/x/..%2f..%2f?a": false,
	} {
		if got := prefix.MatchString(uri) && !ambiguous.MatchString(uri); got != want {
			t.Errorf("exempt(%q) = %v, want %v", uri, got, want)
		}
	}
}

// koroku tells its own paths by the form of the path Caddy's path matcher
// compares.
func TestMatchedPath(t *testing.T) {
	for in, want := range map[string]string{
		"/":                          "/",
		"/.koroku/auth/callback":     "/.koroku/auth/callback",
		"/.KOROKU/Auth/x":            "/.koroku/auth/x",
		"/graphql/../.koroku/auth/x": "/.koroku/auth/x",
		"/a/./b//c/":                 "/a/b/c/",
		"//.koroku//auth/":           "/.koroku/auth/",
		"/a/..":                      "/",
		"/../../.koroku":             "/.koroku",
		"/Posts/1":                   "/posts/1",
		"/auth/gate/check/../check":  "/auth/gate/check",
	} {
		if got := MatchedPath(in); got != want {
			t.Errorf("MatchedPath(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]bool{
		"/": true, "/Posts/1": true, "/a/b/": true, "/a/..b/.c": true,
		"/a/../b": false, "/a/./b": false, "/a//b": false, "//": false, "/a/..": false, "/a/.": false, "": false,
	} {
		if got := IsCleanPath(in); got != want {
			t.Errorf("IsCleanPath(%q) = %v, want %v", in, got, want)
		}
	}
}

// The wake header tells koroku that Caddy forwarded a request for a
// sleeping app. Every proxy to koroku either sets it (the wake route) or
// deletes what the client sent (ARCHITECTURE 8.4).
func TestGenerateWakeHeaderOnlyFromTheWakeRoute(t *testing.T) {
	for name, in := range goldenInputs() {
		t.Run(name, func(t *testing.T) {
			out, err := Generate(in)
			if err != nil {
				t.Fatalf("Generate: %v", err)
			}
			var doc any
			if err := json.Unmarshal(out, &doc); err != nil {
				t.Fatal(err)
			}
			sleeping := 0
			for _, app := range in.Apps {
				if app.Sleeping && !app.Stopped {
					sleeping++
				}
			}
			toKoroku, wakes := 0, 0
			var walk func(v any)
			walk = func(v any) {
				switch v := v.(type) {
				case []any:
					for _, e := range v {
						walk(e)
					}
				case map[string]any:
					if v["handler"] == "reverse_proxy" &&
						v["upstreams"].([]any)[0].(map[string]any)["dial"] == in.ConsoleUpstream {
						toKoroku++
						headers, _ := v["headers"].(map[string]any)
						request, _ := headers["request"].(map[string]any)
						set, _ := request["set"].(map[string]any)
						_, sets := set[WakeHeader]
						deletes := reflect.DeepEqual(request["delete"], []any{WakeHeader})
						switch {
						case sets && !deletes:
							wakes++
						case sets || !deletes:
							t.Errorf("a proxy to koroku must set or delete %s: %v", WakeHeader, headers)
						}
					}
					for _, e := range v {
						walk(e)
					}
				}
			}
			walk(doc)
			if toKoroku == 0 {
				t.Error("found no proxy to koroku")
			}
			if wakes != sleeping {
				t.Errorf("%d wake routes, want %d (one per sleeping app)", wakes, sleeping)
			}
		})
	}
}

// The two regular expressions that remove the gate cookie must leave every
// other cookie intact, wherever the gate cookie sits in the header.
func TestGateCookieStripping(t *testing.T) {
	out, err := Generate(goldenInputs()["protected"])
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`"search_regexp": ("(?:[^"\\]|\\.)*")`)
	var exprs []*regexp.Regexp
	seen := map[string]bool{}
	for _, m := range re.FindAllStringSubmatch(string(out), -1) {
		var expr string
		if err := json.Unmarshal([]byte(m[1]), &expr); err != nil {
			t.Fatal(err)
		}
		if !seen[expr] {
			seen[expr] = true
			exprs = append(exprs, regexp.MustCompile(expr))
		}
	}
	if len(exprs) != 2 {
		t.Fatalf("found %d distinct expressions, want 2", len(exprs))
	}
	for in, want := range map[string]string{
		GateCookie + "=abc":                "",
		GateCookie + "=abc; a=1":           "a=1",
		"a=1; " + GateCookie + "=abc":      "a=1",
		"a=1; " + GateCookie + "=abc; b=2": "a=1; b=2",
		"a=1;" + GateCookie + "=abc;b=2":   "a=1;b=2",
		"a=1; b=2":                         "a=1; b=2",
		"x" + GateCookie + "=keep; a=1":    "x" + GateCookie + "=keep; a=1",
		"a=1; my" + GateCookie + "=keep":   "a=1; my" + GateCookie + "=keep",
	} {
		got := in
		for _, e := range exprs {
			got = e.ReplaceAllString(got, "")
		}
		if got != want {
			t.Errorf("strip(%q) = %q, want %q", in, got, want)
		}
	}
}

// The proxies to an app's own port hold requests for 30 s while the app
// restarts, and every proxy to koroku (the console, the gate and the wake
// route) for 10 s while koroku restarts (ARCHITECTURE 8).
func TestGenerateHoldsRequests(t *testing.T) {
	for name, in := range goldenInputs() {
		t.Run(name, func(t *testing.T) {
			out, err := Generate(in)
			if err != nil {
				t.Fatalf("Generate: %v", err)
			}
			var doc any
			if err := json.Unmarshal(out, &doc); err != nil {
				t.Fatal(err)
			}
			appDials := map[string]bool{}
			want := 0
			for _, app := range in.Apps {
				appDials["127.0.0.1:"+strconv.Itoa(app.HostPort)] = true
				if !app.Stopped && !app.Sleeping {
					want++
				}
			}
			held := 0
			var walk func(v any)
			walk = func(v any) {
				switch v := v.(type) {
				case []any:
					for _, e := range v {
						walk(e)
					}
				case map[string]any:
					if v["handler"] == "reverse_proxy" {
						dial := v["upstreams"].([]any)[0].(map[string]any)["dial"].(string)
						lb, hasLB := v["load_balancing"]
						switch {
						case appDials[dial]:
							held++
							wantLB := map[string]any{"try_duration": "30s", "try_interval": "1s"}
							if !reflect.DeepEqual(lb, wantLB) {
								t.Errorf("proxy to %s: load_balancing = %v, want %v", dial, lb, wantLB)
							}
						default:
							wantLB := map[string]any{"try_duration": "10s", "try_interval": "250ms"}
							if !hasLB || !reflect.DeepEqual(lb, wantLB) {
								t.Errorf("proxy to koroku at %s: load_balancing = %v, want %v", dial, lb, wantLB)
							}
						}
					}
					for _, e := range v {
						walk(e)
					}
				}
			}
			walk(doc)
			if held != want {
				t.Errorf("%d proxies to app ports, want %d (one per running app)", held, want)
			}
		})
	}
}
