package api

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/tricknotes/koroku/internal/clock"
	"github.com/tricknotes/koroku/internal/health"
	"github.com/tricknotes/koroku/internal/store"
)

// HealthPath is where outside monitoring and koroku's own watchdog ask
// whether koroku works (ARCHITECTURE 10.11).
const HealthPath = "/healthz"

const (
	// healthTTL is how long an answer is reused: anyone can ask, and only
	// one question in this long reaches the database.
	healthTTL = 5 * time.Second
	// healthDBTimeout bounds the read of the database.
	healthDBTimeout = 2 * time.Second
)

// healthReport is the body of GET /healthz. Failing holds names only: the
// endpoint needs no login, so no error text, app or path leaves it.
type healthReport struct {
	Status  string   `json:"status"`
	Failing []string `json:"failing,omitempty"`
}

type healthCheck struct {
	store *store.Store
	loops *health.Monitor
	clock clock.Clock

	mu     sync.Mutex
	at     time.Time
	report healthReport
}

func (h *healthCheck) check(ctx context.Context) healthReport {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.clock.Now()
	if !h.at.IsZero() && now.Sub(h.at) < healthTTL {
		return h.report
	}
	var failing []string
	if h.store != nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), healthDBTimeout)
		err := h.store.Ping(ctx)
		cancel()
		if err != nil {
			failing = append(failing, "db")
		}
	}
	for _, name := range h.loops.Stalled() {
		failing = append(failing, "loop:"+name)
	}
	report := healthReport{Status: "ok"}
	if len(failing) > 0 {
		report = healthReport{Status: "unhealthy", Failing: failing}
	}
	h.at, h.report = now, report
	return report
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	report := s.health.check(r.Context())
	w.Header().Set("Cache-Control", "no-store")
	status := http.StatusOK
	if report.Status != "ok" {
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, status, report)
}
