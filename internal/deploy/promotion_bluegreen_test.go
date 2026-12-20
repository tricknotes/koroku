package deploy

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/tricknotes/koroku/internal/compose"
	"github.com/tricknotes/koroku/internal/runner"
	"github.com/tricknotes/koroku/internal/store"
)

// A promotion is an ordinary deployment of the production app: whether it
// replaces the public service side by side follows the production app's
// own blue/green setting, whatever the staging app uses (ARCHITECTURE 7.2,
// 9.7).

// promotionBGHarness has the apps blog-staging and blog with their
// containers simulated per Compose project.
type promotionBGHarness struct {
	*harness
	mu      sync.Mutex
	sims    map[string]*containers
	current *containers
}

func newPromotionBGHarness(t *testing.T, stagingBlueGreen, prodBlueGreen bool) *promotionBGHarness {
	t.Helper()
	h := newHarness(t, nil)
	p := &promotionBGHarness{harness: h, sims: map[string]*containers{}}
	for slug, on := range map[string]bool{"blog-staging": stagingBlueGreen, "blog": prodBlueGreen} {
		app := h.createApp(slug)
		if _, err := h.store.AllocateAltHostPort(context.Background(), app.ID, 20000, 20999); err != nil {
			t.Fatal(err)
		}
		app = h.reload(slug)
		app.BlueGreen, app.BlueGreenDrainSeconds = on, 0
		if err := h.store.UpdateApp(context.Background(), app, h.clock.Now()); err != nil {
			t.Fatal(err)
		}
		all := []string{"db", "migrate", "web", "worker"}
		if on {
			all = []string{"db", "migrate", "web-blue", "worker"}
		}
		p.sims[app.ProjectName()] = &containers{all: all}
	}
	h.mu.Lock()
	h.repoServices = bgRepoServices
	h.servicesFor = func(cmd runner.Cmd) string {
		if _, merged := composeSubcommand(cmd.Args); !merged {
			return bgRepoServices
		}
		app := h.reload(strings.TrimPrefix(projectOf(cmd.Args), "koroku-"))
		if slices.Contains(cmd.Args, compose.DisabledProfile) {
			return bgMergedFor(app)
		}
		return strings.ReplaceAll(bgPlainMerged, `"published": "20000"`, fmt.Sprintf(`"published": "%d"`, app.HostPort))
	}
	h.psOutput = func() string { return p.sim().ps() }
	h.onCompose = func(_ context.Context, _ string, cmd runner.Cmd) error {
		p.mu.Lock()
		p.current = p.sims[projectOf(cmd.Args)]
		p.mu.Unlock()
		p.sim().follow(cmd)
		return nil
	}
	h.mu.Unlock()
	h.start()
	return p
}

func (p *promotionBGHarness) sim() *containers {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.current == nil {
		return &containers{}
	}
	return p.current
}

func (p *promotionBGHarness) running(project string) []string {
	var out []string
	for name, state := range p.sims[project].get() {
		if state == "running" {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// bgMergedFor is bgMergedServices with the app's own ports and release
// image.
func bgMergedFor(app store.App) string {
	s := strings.ReplaceAll(bgMergedServices, `"published": "20000"`, fmt.Sprintf(`"published": "%d"`, app.HostPort))
	s = strings.ReplaceAll(s, `"published": "20001"`, fmt.Sprintf(`"published": "%d"`, app.AltHostPort))
	return strings.ReplaceAll(s, `"image": "koroku-blog-web:r1"`, fmt.Sprintf(`"image": "%s-web:r1"`, app.ProjectName()))
}

func (p *promotionBGHarness) promoteStaging() (source, promoted store.Deployment) {
	p.t.Helper()
	source = p.deploy("blog-staging", shaA)
	if source.Status != store.StatusSucceeded {
		p.t.Fatalf("staging deployment = %+v\n%s", source, p.log("blog-staging", source.ID))
	}
	d, err := p.engine.EnqueuePromotion(context.Background(), p.reload("blog"), source)
	if err != nil {
		p.t.Fatalf("EnqueuePromotion: %v", err)
	}
	promoted = p.wait(d.ID)
	if promoted.Status != store.StatusSucceeded {
		p.t.Fatalf("promotion = %+v\n%s", promoted, p.log("blog", promoted.ID))
	}
	return source, promoted
}

func TestPromotionToBlueGreenProductionFromPlainStaging(t *testing.T) {
	p := newPromotionBGHarness(t, false, true)
	source, d := p.promoteStaging()

	if source.WebColor != "" {
		t.Errorf("staging deployed in colour %q", source.WebColor)
	}
	if d.WebColor != store.ColorBlue {
		t.Errorf("promotion colour = %q, want blue", d.WebColor)
	}
	if got, want := p.running("koroku-blog"), []string{"db", "web-blue", "worker"}; !slices.Equal(got, want) {
		t.Errorf("production running = %v, want %v", got, want)
	}
	log := p.log("blog", d.ID)
	if !strings.Contains(log, "start Starting blue on port") {
		t.Errorf("production log:\n%s", log)
	}
	// The staging image serves both colours.
	if !strings.Contains(log, "web: reusing koroku-blog-staging-web:r") {
		t.Errorf("the staging image was not reused:\n%s", log)
	}
}

func TestPromotionToPlainProductionFromBlueGreenStaging(t *testing.T) {
	p := newPromotionBGHarness(t, true, false)
	source, d := p.promoteStaging()

	if source.WebColor != store.ColorBlue {
		t.Errorf("staging colour = %q, want blue", source.WebColor)
	}
	if d.WebColor != "" {
		t.Errorf("promotion colour = %q, want none", d.WebColor)
	}
	if got, want := p.running("koroku-blog"), []string{"db", "web", "worker"}; !slices.Equal(got, want) {
		t.Errorf("production running = %v, want %v", got, want)
	}
	log := p.log("blog", d.ID)
	if strings.Contains(log, "Starting blue") || strings.Contains(log, "Starting green") {
		t.Errorf("production deployed side by side:\n%s", log)
	}
	if !strings.Contains(log, "web: reusing koroku-blog-staging-web:r") {
		t.Errorf("the staging image was not reused:\n%s", log)
	}
	// Staging keeps its colour.
	if app := p.reload("blog-staging"); app.WebColor != store.ColorBlue {
		t.Errorf("staging colour after the promotion = %q", app.WebColor)
	}
}
