// Package memo keeps the results of slow reads (external commands) for a
// short while, so that screens asking for the same thing do not each pay
// for it (ARCHITECTURE 9.11).
package memo

import (
	"context"
	"sync"
	"time"

	"github.com/tricknotes/koroku/internal/clock"
)

// Cache holds one value per key for at most TTL and lets concurrent callers
// of the same key share a single read. Errors are never kept.
//
// Values are handed to every caller as they are: a caller that changes a
// slice or map it got must copy it first.
type Cache[K comparable, V any] struct {
	ttl   time.Duration
	clock clock.Clock

	mu sync.Mutex
	// generation counts the invalidations. A read that began before one
	// must not fill the cache after it.
	generation uint64
	entries    map[K]entry[V]
	flights    map[K]*flight[V]
}

type entry[V any] struct {
	value   V
	expires time.Time
}

type flight[V any] struct {
	done  chan struct{}
	value V
	err   error
}

// New returns a Cache whose values live for ttl. A nil clk is the wall clock.
func New[K comparable, V any](ttl time.Duration, clk clock.Clock) *Cache[K, V] {
	if clk == nil {
		clk = clock.System{}
	}
	return &Cache[K, V]{
		ttl:     ttl,
		clock:   clk,
		entries: map[K]entry[V]{},
		flights: map[K]*flight[V]{},
	}
}

// Get returns the value of key, calling load when the cache has none that
// is fresh. While a load of key runs, other callers wait for its result
// instead of starting their own. A nil Cache calls load every time.
func (c *Cache[K, V]) Get(ctx context.Context, key K, load func(context.Context) (V, error)) (V, error) {
	if c == nil {
		return load(ctx)
	}
	for {
		c.mu.Lock()
		if e, ok := c.entries[key]; ok && c.clock.Now().Before(e.expires) {
			c.mu.Unlock()
			return e.value, nil
		}
		if f, ok := c.flights[key]; ok {
			c.mu.Unlock()
			select {
			case <-f.done:
			case <-ctx.Done():
				var zero V
				return zero, ctx.Err()
			}
			if f.err == nil {
				return f.value, nil
			}
			// The load ran under another caller's context and may have
			// failed only because that caller left: read again.
			continue
		}
		f := &flight[V]{done: make(chan struct{})}
		c.flights[key] = f
		generation := c.generation
		c.mu.Unlock()

		f.value, f.err = load(ctx)

		c.mu.Lock()
		if c.flights[key] == f {
			delete(c.flights, key)
		}
		if f.err == nil && generation == c.generation {
			now := c.clock.Now()
			for k, e := range c.entries {
				if !now.Before(e.expires) {
					delete(c.entries, k)
				}
			}
			c.entries[key] = entry[V]{value: f.value, expires: now.Add(c.ttl)}
		}
		c.mu.Unlock()
		close(f.done)
		return f.value, f.err
	}
}

// Invalidate forgets every value. Loads that are running still answer their
// callers, and callers arriving from now on start a new one.
func (c *Cache[K, V]) Invalidate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	clear(c.entries)
	clear(c.flights)
}
