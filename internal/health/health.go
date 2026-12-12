// Package health tells whether koroku's long-running loops still go round
// (ARCHITECTURE 10.11). Each loop beats whenever it comes back from waiting
// and marks the long work it does as busy; a loop that is neither busy nor
// beating for long enough has stopped or is stuck outside its work.
package health

import (
	"slices"
	"sync"
	"time"

	"github.com/tricknotes/koroku/internal/clock"
)

// MinStaleAfter is the shortest silence that counts as a stopped loop,
// whatever its interval: loops that wait a few seconds may still take a
// while for the reads between their waits.
const MinStaleAfter = 5 * time.Minute

// staleIntervals is how many of its own intervals a loop may miss.
const staleIntervals = 3

// Monitor holds the loops. A nil *Monitor hands out nil loops, which track
// nothing.
type Monitor struct {
	Clock clock.Clock

	mu    sync.Mutex
	loops []*Loop
}

// Loop is one long-running loop. The methods of a nil *Loop do nothing, so
// that a loop built without a Monitor (in tests) needs no checks.
type Loop struct {
	m          *Monitor
	name       string
	staleAfter time.Duration

	// Guarded by m.mu.
	last time.Time
	busy int
}

// Loop registers a loop that waits about every between its rounds. It
// counts as having beaten now.
func (m *Monitor) Loop(name string, every time.Duration) *Loop {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l := &Loop{m: m, name: name, staleAfter: max(staleIntervals*every, MinStaleAfter), last: m.Clock.Now()}
	m.loops = append(m.loops, l)
	return l
}

// Beat records that the loop came round.
func (l *Loop) Beat() {
	if l == nil {
		return
	}
	l.m.mu.Lock()
	defer l.m.mu.Unlock()
	l.last = l.m.Clock.Now()
}

// Busy marks the start of long work that has its own limits; the loop does
// not count as stopped until the returned function is called, which also
// beats.
func (l *Loop) Busy() (done func()) {
	if l == nil {
		return func() {}
	}
	l.m.mu.Lock()
	l.busy++
	l.m.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			l.m.mu.Lock()
			defer l.m.mu.Unlock()
			l.busy--
			l.last = l.m.Clock.Now()
		})
	}
}

// Stalled lists, sorted, the names of the loops that are not busy and have
// not beaten for longer than they may.
func (m *Monitor) Stalled() []string {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.Clock.Now()
	var names []string
	for _, l := range m.loops {
		if l.busy == 0 && now.Sub(l.last) > l.staleAfter {
			names = append(names, l.name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}
