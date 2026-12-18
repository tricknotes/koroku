package idle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tricknotes/koroku/internal/caddy"
	"github.com/tricknotes/koroku/internal/clock"
	"github.com/tricknotes/koroku/internal/deploy"
	"github.com/tricknotes/koroku/internal/store"
)

var t0 = time.Date(2026, 11, 22, 3, 0, 0, 0, time.UTC)

type fakeSleeper struct {
	mu    sync.Mutex
	slugs []string
	err   error
	st    *store.Store
	clock *clock.Fake
}

func (f *fakeSleeper) Sleep(ctx context.Context, app store.App) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.slugs = append(f.slugs, app.Slug)
	if f.err != nil {
		return f.err
	}
	_, err := f.st.MarkAppSleeping(ctx, app.ID, f.clock.Now())
	return err
}

func (f *fakeSleeper) slept() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.slugs)
}

type fixture struct {
	t       *testing.T
	st      *store.Store
	clock   *clock.Fake
	sleeper *fakeSleeper
	tracker *Tracker
	logDir  string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	clk := clock.NewFake(t0)
	f := &fixture{t: t, st: st, clock: clk, logDir: t.TempDir()}
	f.sleeper = &fakeSleeper{st: st, clock: clk}
	f.tracker = &Tracker{
		Store: st, Sleeper: f.sleeper, Clock: clk,
		AccessLogDir: f.logDir, ConsoleURL: "https://console.dev.example.com",
	}
	return f
}

// app creates a deployed app; minutes 0 leaves idle sleep off.
func (f *fixture) app(slug string, minutes int, protected bool) store.App {
	f.t.Helper()
	ctx := context.Background()
	app, err := f.st.CreateApp(ctx, store.App{
		Slug: slug, RepoFullName: "octo/" + slug, DefaultBranch: "main",
		WebService: "web", WebPort: 3000, HealthcheckPath: "/",
	}, 20000, 20999, t0)
	if err != nil {
		f.t.Fatal(err)
	}
	app.IdleSleep, app.AccessProtection = minutes > 0, protected
	if minutes > 0 {
		app.IdleSleepMinutes = minutes
	}
	if err := f.st.UpdateApp(ctx, app, t0); err != nil {
		f.t.Fatal(err)
	}
	f.deploy(app)
	return app
}

func (f *fixture) deploy(app store.App) {
	f.t.Helper()
	ctx := context.Background()
	d, _, err := f.st.EnqueueDeployment(ctx, app.ID, "main", strings.Repeat("a", 40), "", t0)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.st.StartDeployment(ctx, d.ID, t0); err != nil {
		f.t.Fatal(err)
	}
	if err := f.st.FinishDeployment(ctx, d.ID, store.StatusSucceeded, "", t0); err != nil {
		f.t.Fatal(err)
	}
}

// pass advances the clock and runs one check.
func (f *fixture) pass(d time.Duration) {
	f.clock.Advance(d)
	f.tracker.Check(context.Background())
}

// entry is an access log entry as the generated proxy configuration writes
// it: no headers, the Location of the response as a field of its own.
func entry(status int, location string) []byte {
	return []byte(`{"level":"info","ts":1795457699.7890637,"logger":"http.log.access.blog.app","msg":"handled request",` +
		`"request":{"remote_ip":"203.0.113.5","remote_port":"59528","client_ip":"203.0.113.5","proto":"HTTP/2.0","method":"GET","host":"blog.dev.example.com","uri":"/"},` +
		`"bytes_read":0,"user_id":"","duration":0.000584597,"size":0,"status":` + strconv.Itoa(status) +
		`,"location":"` + location + `","user_agent":"Mozilla/5.0"}`)
}

func TestIdleAppGoesToSleep(t *testing.T) {
	f := newFixture(t)
	f.app("blog", 30, false)
	f.app("shop", 0, false) // not opted in

	f.pass(time.Minute) // first look: every app counts as just used
	f.pass(20 * time.Minute)
	f.tracker.Observe("blog", entry(200, ""))
	f.pass(29 * time.Minute)
	if got := f.sleeper.slept(); len(got) != 0 {
		t.Fatalf("slept too early: %v", got)
	}
	f.pass(time.Minute)
	if got := f.sleeper.slept(); !slices.Equal(got, []string{"blog"}) {
		t.Fatalf("slept = %v, want [blog]", got)
	}
	// Asleep: not put to sleep again.
	f.pass(time.Hour)
	if got := f.sleeper.slept(); len(got) != 1 {
		t.Errorf("slept again: %v", got)
	}
}

func TestStartupCountsAsUse(t *testing.T) {
	f := newFixture(t)
	f.app("blog", 30, false)
	// The app has been idle for days, but koroku just started.
	f.clock.Advance(72 * time.Hour)
	f.pass(time.Minute)
	f.pass(29 * time.Minute)
	if got := f.sleeper.slept(); len(got) != 0 {
		t.Errorf("slept right after the start: %v", got)
	}
}

func TestWakingCountsAsUse(t *testing.T) {
	f := newFixture(t)
	blog := f.app("blog", 30, false)
	f.pass(time.Minute)
	f.pass(31 * time.Minute)
	if got := f.sleeper.slept(); len(got) != 1 {
		t.Fatalf("slept = %v", got)
	}
	// Woken (by a request through koroku, or the console) long after.
	f.clock.Advance(5 * time.Hour)
	if _, err := f.st.MarkAppAwake(context.Background(), blog.ID); err != nil {
		t.Fatal(err)
	}
	f.pass(time.Minute)
	f.pass(20 * time.Minute)
	if got := f.sleeper.slept(); len(got) != 1 {
		t.Errorf("slept right after waking: %v", got)
	}
	// A new release counts as use too.
	f.pass(5 * time.Minute)
	f.deploy(blog)
	f.pass(time.Minute)
	f.pass(20 * time.Minute)
	if got := f.sleeper.slept(); len(got) != 1 {
		t.Errorf("slept right after a deployment: %v", got)
	}
}

func TestGateAnswersDoNotKeepAProtectedAppAwake(t *testing.T) {
	f := newFixture(t)
	f.app("staging", 30, true)
	f.app("public", 30, false)
	f.pass(time.Minute)
	f.pass(20 * time.Minute)
	for _, slug := range []string{"staging", "public"} {
		f.tracker.Observe(slug, entry(302, "https://console.dev.example.com/auth/gate?host=x&return=%2F"))
		f.tracker.Observe(slug, entry(401, ""))
	}
	f.pass(11 * time.Minute)
	if got := f.sleeper.slept(); !slices.Equal(got, []string{"staging"}) {
		t.Fatalf("slept = %v: the gate's answers keep only an unprotected app awake", got)
	}
	// A request that passed the gate counts, and so does an app's own redirect.
	if !counts(entry(200, ""), true, f.tracker.ConsoleURL) ||
		!counts(entry(302, "https://staging.example.org/login"), true, f.tracker.ConsoleURL) {
		t.Error("requests that reached the app must count")
	}
	// An entry that cannot be read is not known to have passed the gate.
	// Without a gate, every entry is a request.
	cut := entry(200, "")[:40]
	if counts(cut, true, f.tracker.ConsoleURL) || counts([]byte("not json"), true, f.tracker.ConsoleURL) {
		t.Error("an unreadable entry must not keep a protected app awake")
	}
	if !counts(cut, false, f.tracker.ConsoleURL) {
		t.Error("every entry of an unprotected app must count")
	}
}

func TestChangedLogWithoutEntriesCountsAsUse(t *testing.T) {
	f := newFixture(t)
	f.app("blog", 30, false)
	path := filepath.Join(f.logDir, "blog.log")
	if err := os.WriteFile(path, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.pass(time.Minute)
	f.pass(25 * time.Minute)
	// The file grows, but the collector delivers nothing.
	if err := os.WriteFile(path, []byte("{}\n{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.pass(time.Minute)
	f.pass(25 * time.Minute)
	if got := f.sleeper.slept(); len(got) != 0 {
		t.Fatalf("slept although the access log changed: %v", got)
	}
	// Gate answers that were delivered do not trigger the safeguard.
	f.app("guarded", 30, true)
	gpath := filepath.Join(f.logDir, "guarded.log")
	_ = os.WriteFile(gpath, []byte("{}\n"), 0o644)
	f.pass(time.Minute)
	f.pass(25 * time.Minute)
	_ = os.WriteFile(gpath, []byte("{}\n{}\n"), 0o644)
	f.tracker.Observe("guarded", entry(401, ""))
	f.pass(6 * time.Minute)
	if got := f.sleeper.slept(); !slices.Contains(got, "guarded") {
		t.Errorf("slept = %v, want guarded", got)
	}
}

func TestBusyHostAndBusyAppsWait(t *testing.T) {
	f := newFixture(t)
	f.app("blog", 30, false)
	busy := true
	f.tracker.Busy = func() bool { return busy }
	f.pass(time.Minute)
	f.pass(31 * time.Minute)
	if got := f.sleeper.slept(); len(got) != 0 {
		t.Fatalf("slept during a backup: %v", got)
	}
	busy = false
	f.sleeper.err = deploy.ErrBusy
	f.pass(time.Minute)
	f.sleeper.err = nil
	f.pass(time.Minute)
	if got := f.sleeper.slept(); !slices.Equal(got, []string{"blog", "blog"}) {
		t.Errorf("slept = %v: a busy app is tried again on the next check", got)
	}
}

// fakeProxy answers Upstreams from a map by dial address, or fails.
type fakeProxy struct {
	requests map[string]int
	err      error
	calls    int
}

func (f *fakeProxy) Upstreams(ctx context.Context) (map[string]int, error) {
	f.calls++
	return f.requests, f.err
}

func TestOpenRequestsKeepAnAppAwake(t *testing.T) {
	f := newFixture(t)
	blog := f.app("blog", 30, false)
	shop := f.app("shop", 30, false)
	chat := f.app("chat", 30, false)
	wiki := f.app("wiki", 30, false)
	if _, err := f.st.AllocateAltHostPort(context.Background(), shop.ID, 20000, 20999); err != nil {
		t.Fatal(err)
	}
	shop, err := f.st.GetAppByID(context.Background(), shop.ID)
	if err != nil {
		t.Fatal(err)
	}
	// blog has a WebSocket on its port, shop one on its second (green)
	// port, chat one that koroku forwards since a wake; wiki has none.
	proxy := &fakeProxy{requests: map[string]int{
		caddy.AppUpstream(blog.HostPort):    1,
		caddy.AppUpstream(shop.AltHostPort): 2,
		caddy.AppUpstream(wiki.HostPort):    0,
		"127.0.0.1:8080":                    5,
	}}
	forwarded := map[string]int{chat.Slug: 1}
	f.tracker.Proxy = proxy
	f.tracker.Forwarded = func(slug string) int { return forwarded[slug] }

	f.pass(time.Minute)
	if proxy.calls != 0 {
		t.Errorf("the proxy was asked %d times while no app was idle", proxy.calls)
	}
	f.pass(30 * time.Minute)
	if got := f.sleeper.slept(); !slices.Equal(got, []string{"wiki"}) {
		t.Fatalf("slept = %v, want only [wiki]", got)
	}

	// The connections close without another request: each app sleeps a
	// full idle time after it was last seen in use.
	proxy.requests = map[string]int{}
	forwarded = map[string]int{}
	f.pass(29 * time.Minute)
	if got := f.sleeper.slept(); len(got) != 1 {
		t.Fatalf("slept too early after the connections closed: %v", got)
	}
	f.pass(time.Minute)
	got := f.sleeper.slept()
	slices.Sort(got)
	if !slices.Equal(got, []string{"blog", "chat", "shop", "wiki"}) {
		t.Errorf("slept = %v, want all four", got)
	}
}

func TestNothingSleepsWhileTheProxyCannotBeAsked(t *testing.T) {
	f := newFixture(t)
	f.app("blog", 30, false)
	proxy := &fakeProxy{err: errors.New("connection refused")}
	f.tracker.Proxy = proxy

	f.pass(time.Minute)
	f.pass(30 * time.Minute)
	f.pass(time.Minute)
	if got := f.sleeper.slept(); len(got) != 0 {
		t.Fatalf("slept = %v while the proxy did not answer", got)
	}
	// It answers again: the app was idle all along and sleeps at once.
	proxy.err = nil
	f.pass(time.Minute)
	if got := f.sleeper.slept(); !slices.Equal(got, []string{"blog"}) {
		t.Errorf("slept = %v, want [blog]", got)
	}
}

func TestInFlightCountsUntilDone(t *testing.T) {
	var f InFlight
	if got := f.Count("blog"); got != 0 {
		t.Fatalf("Count = %d before any request", got)
	}
	doneA := f.Begin("blog")
	doneB := f.Begin("blog")
	doneShop := f.Begin("shop")
	if blog, shop := f.Count("blog"), f.Count("shop"); blog != 2 || shop != 1 {
		t.Fatalf("Count = %d for blog and %d for shop, want 2 and 1", blog, shop)
	}
	doneA()
	doneA() // a second call counts nothing
	if got := f.Count("blog"); got != 1 {
		t.Errorf("Count = %d after one of two ended, want 1", got)
	}
	doneB()
	doneShop()
	if blog, shop := f.Count("blog"), f.Count("shop"); blog != 0 || shop != 0 {
		t.Errorf("Count = %d and %d after all ended, want 0", blog, shop)
	}
}
