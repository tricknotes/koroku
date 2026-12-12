package health

import (
	"slices"
	"testing"
	"time"

	"github.com/tricknotes/koroku/internal/clock"
)

func TestStalled(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	m := &Monitor{Clock: clk}
	fast := m.Loop("fast", 15*time.Second) // stale after the 5 minute floor
	m.Loop("slow", 10*time.Minute)         // stale after 30 minutes

	clk.Advance(5 * time.Minute)
	if got := m.Stalled(); len(got) != 0 {
		t.Fatalf("at the limit: stalled %v, want none", got)
	}
	clk.Advance(time.Second)
	if got := m.Stalled(); !slices.Equal(got, []string{"fast"}) {
		t.Fatalf("stalled %v, want [fast]", got)
	}
	fast.Beat()
	if got := m.Stalled(); len(got) != 0 {
		t.Fatalf("after a beat: stalled %v, want none", got)
	}

	clk.Advance(25 * time.Minute)
	fast.Beat()
	if got := m.Stalled(); !slices.Equal(got, []string{"slow"}) {
		t.Fatalf("stalled %v, want [slow]", got)
	}
}

func TestBusyIsNotStalled(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	m := &Monitor{Clock: clk}
	l := m.Loop("deploy", 15*time.Second)

	done := l.Busy()
	clk.Advance(3 * time.Hour)
	if got := m.Stalled(); len(got) != 0 {
		t.Fatalf("while busy: stalled %v, want none", got)
	}
	done()
	done() // a second call changes nothing
	if got := m.Stalled(); len(got) != 0 {
		t.Fatalf("right after the work: stalled %v, want none", got)
	}
	clk.Advance(6 * time.Minute)
	if got := m.Stalled(); !slices.Equal(got, []string{"deploy"}) {
		t.Fatalf("stalled %v, want [deploy]", got)
	}
}

func TestNilIsSafe(t *testing.T) {
	var m *Monitor
	l := m.Loop("x", time.Second)
	l.Beat()
	l.Busy()()
	if got := m.Stalled(); got != nil {
		t.Fatalf("stalled %v, want nil", got)
	}
}
