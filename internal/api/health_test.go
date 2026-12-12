package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/tricknotes/koroku/internal/clock"
	"github.com/tricknotes/koroku/internal/health"
)

func healthRequest(t *testing.T, h http.Handler, method, host string) (*httptest.ResponseRecorder, healthReport) {
	t.Helper()
	req := httptest.NewRequest(method, "https://"+host+HealthPath, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var report healthReport
	if method == http.MethodGet && rec.Code != http.StatusNotFound {
		if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
			t.Fatalf("decode %q: %v", rec.Body, err)
		}
	}
	return rec, report
}

func TestHealthWithoutLogin(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	monitor := &health.Monitor{Clock: clk}
	loop := monitor.Loop("deploy", 15*time.Second)
	h := newTestServer(t, func(o *Options) {
		o.Auth = AuthOptions{AllowedUserID: 1, ConsoleURL: "https://console.dev.example.com"}
		o.Clock = clk
		o.Health = monitor
	}).Handler()

	rec, report := healthRequest(t, h, http.MethodGet, "console.dev.example.com")
	if rec.Code != http.StatusOK || report.Status != "ok" || len(report.Failing) != 0 {
		t.Fatalf("healthy: %d %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	if rec, _ := healthRequest(t, h, http.MethodHead, "console.dev.example.com"); rec.Code != http.StatusOK {
		t.Errorf("HEAD: %d", rec.Code)
	}

	// The loop stops beating; the cached answer holds for a few seconds.
	clk.Advance(health.MinStaleAfter + time.Second)
	loop.Beat()
	clk.Advance(health.MinStaleAfter + time.Second)
	rec, report = healthRequest(t, h, http.MethodGet, "console.dev.example.com")
	if rec.Code != http.StatusServiceUnavailable || report.Status != "unhealthy" ||
		!slices.Equal(report.Failing, []string{"loop:deploy"}) {
		t.Fatalf("stalled loop: %d %s", rec.Code, rec.Body)
	}
	loop.Beat()
	clk.Advance(healthTTL - time.Millisecond)
	if rec, _ := healthRequest(t, h, http.MethodGet, "console.dev.example.com"); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("within the TTL: %d, want the cached 503", rec.Code)
	}
	clk.Advance(time.Millisecond)
	if rec, _ := healthRequest(t, h, http.MethodGet, "console.dev.example.com"); rec.Code != http.StatusOK {
		t.Errorf("after the TTL: %d %s", rec.Code, rec.Body)
	}
}

func TestHealthReportsDatabase(t *testing.T) {
	srv := newTestServer(t, func(o *Options) {
		o.Auth = AuthOptions{AllowedUserID: 1, ConsoleURL: "https://console.dev.example.com"}
	})
	if err := srv.store.Close(); err != nil {
		t.Fatal(err)
	}
	rec, report := healthRequest(t, srv.Handler(), http.MethodGet, "console.dev.example.com")
	if rec.Code != http.StatusServiceUnavailable || !slices.Equal(report.Failing, []string{"db"}) {
		t.Fatalf("closed database: %d %s", rec.Code, rec.Body)
	}
}

func TestHealthNotOnAppHosts(t *testing.T) {
	h := newTestServer(t, func(o *Options) {
		o.Auth = AuthOptions{AllowedUserID: 1, ConsoleURL: "https://console.dev.example.com"}
	}).Handler()
	if rec, _ := healthRequest(t, h, http.MethodGet, "shop.dev.example.com"); rec.Code != http.StatusNotFound {
		t.Fatalf("app host: %d %s", rec.Code, rec.Body)
	}
}
