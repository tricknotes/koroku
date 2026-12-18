// Package memo keeps the results of slow reads (external commands) for a
// short while, so that screens asking for the same thing do not each pay
// for it (ARCHITECTURE 9.11).
package memo

import (
	"context"
	"fmt"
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
	stale time.Duration
	clock clock.Clock

	mu sync.Mutex
	// generation counts the invalidations. A read that began before one
	// must not fill the cache after it.
	generation uint64
	entries    map[K]entry[V]
	flights    map[K]*flight[V]
}

type entry[V any] struct {
	value  V
	loaded time.Time
}

// refreshTimeout bounds a load that no caller waits for.
const refreshTimeout = time.Minute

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

// ServeStale makes Get answer at once with a value that is up to d past
// its TTL, while one load that no caller waits for replaces it. It is for
// reads that take longer than their callers should wait and whose callers
// come back soon. It must be called before the Cache is used.
func (c *Cache[K, V]) ServeStale(d time.Duration) *Cache[K, V] {
	c.stale = d
	return c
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
		if e, ok := c.entries[key]; ok {
			age := c.clock.Now().Sub(e.loaded)
			if age < c.ttl {
				c.mu.Unlock()
				return e.value, nil
			}
			if age < c.ttl+c.stale {
				if _, loading := c.flights[key]; !loading {
					c.refresh(ctx, key, load)
				}
				c.mu.Unlock()
				return e.value, nil
			}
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
		c.land(key, f, generation)
		return f.value, f.err
	}
}

// refresh starts a load of key that no caller waits for. The caller holds
// c.mu. The load outlives the request that started it, so it does not end
// with that request's context.
func (c *Cache[K, V]) refresh(ctx context.Context, key K, load func(context.Context) (V, error)) {
	f := &flight[V]{done: make(chan struct{})}
	c.flights[key] = f
	generation := c.generation
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), refreshTimeout)
	go func() {
		defer cancel()
		defer c.land(key, f, generation)
		// A panic here would end the process: there is no request around
		// this goroutine whose handler recovers.
		defer func() {
			if r := recover(); r != nil {
				f.err = fmt.Errorf("memo: load panicked: %v", r)
			}
		}()
		f.value, f.err = load(ctx)
	}()
}

// land ends the flight f of key and keeps its value, unless the load failed
// or an invalidation overtook it.
func (c *Cache[K, V]) land(key K, f *flight[V], generation uint64) {
	c.mu.Lock()
	if c.flights[key] == f {
		delete(c.flights, key)
	}
	if f.err == nil && generation == c.generation {
		now := c.clock.Now()
		for k, e := range c.entries {
			if now.Sub(e.loaded) >= c.ttl+c.stale {
				delete(c.entries, k)
			}
		}
		c.entries[key] = entry[V]{value: f.value, loaded: now}
	}
	c.mu.Unlock()
	close(f.done)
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
