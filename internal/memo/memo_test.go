package memo

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tricknotes/koroku/internal/clock"
)

func counting(calls *atomic.Int32, value string, err error) func(context.Context) (string, error) {
	return func(context.Context) (string, error) {
		calls.Add(1)
		return value, err
	}
}

func TestGetKeepsAValueUntilItExpires(t *testing.T) {
	clk := clock.NewFake(time.Unix(0, 0))
	c := New[string, string](time.Minute, clk)
	var calls atomic.Int32
	ctx := context.Background()

	for range 3 {
		got, err := c.Get(ctx, "a", counting(&calls, "one", nil))
		if err != nil || got != "one" {
			t.Fatalf("Get = %q, %v", got, err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("loads = %d, want 1", calls.Load())
	}

	if _, err := c.Get(ctx, "b", counting(&calls, "other", nil)); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("another key did not load: loads = %d", calls.Load())
	}

	clk.Advance(time.Minute)
	got, _ := c.Get(ctx, "a", counting(&calls, "two", nil))
	if got != "two" || calls.Load() != 3 {
		t.Fatalf("after the TTL: Get = %q, loads = %d", got, calls.Load())
	}
}

func TestGetDoesNotKeepErrors(t *testing.T) {
	c := New[string, string](time.Minute, nil)
	var calls atomic.Int32
	ctx := context.Background()

	if _, err := c.Get(ctx, "a", counting(&calls, "", errors.New("boom"))); err == nil {
		t.Fatal("want the error of the load")
	}
	got, err := c.Get(ctx, "a", counting(&calls, "fine", nil))
	if err != nil || got != "fine" || calls.Load() != 2 {
		t.Fatalf("Get = %q, %v, loads = %d", got, err, calls.Load())
	}
}

func TestInvalidateForgetsValues(t *testing.T) {
	c := New[string, string](time.Minute, nil)
	var calls atomic.Int32
	ctx := context.Background()

	_, _ = c.Get(ctx, "a", counting(&calls, "one", nil))
	c.Invalidate()
	got, _ := c.Get(ctx, "a", counting(&calls, "two", nil))
	if got != "two" || calls.Load() != 2 {
		t.Fatalf("Get = %q, loads = %d", got, calls.Load())
	}
}

func TestConcurrentCallersShareOneLoad(t *testing.T) {
	c := New[string, string](time.Minute, nil)
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	load := func(context.Context) (string, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return "shared", nil
	}

	var wg sync.WaitGroup
	results := make([]string, 5)
	get := func(i int) {
		defer wg.Done()
		results[i], _ = c.Get(context.Background(), "a", load)
	}
	wg.Add(1)
	go get(0)
	<-started
	for i := 1; i < len(results); i++ {
		wg.Add(1)
		go get(i)
	}
	// Give the followers time to find the running load.
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()

	if calls.Load() != 1 {
		t.Fatalf("loads = %d, want 1", calls.Load())
	}
	for i, got := range results {
		if got != "shared" {
			t.Fatalf("caller %d got %q", i, got)
		}
	}
}

func TestALoadOvertakenByInvalidateIsNotKept(t *testing.T) {
	c := New[string, string](time.Minute, nil)
	ctx := context.Background()
	var calls atomic.Int32

	got, _ := c.Get(ctx, "a", func(context.Context) (string, error) {
		// What this load read is out of date by the time it returns.
		c.Invalidate()
		return "old", nil
	})
	if got != "old" {
		t.Fatalf("the caller of the load got %q", got)
	}
	got, _ = c.Get(ctx, "a", counting(&calls, "new", nil))
	if got != "new" || calls.Load() != 1 {
		t.Fatalf("Get = %q, loads = %d", got, calls.Load())
	}
}

func TestAWaiterReadsAgainWhenTheSharedLoadFails(t *testing.T) {
	c := New[string, string](time.Minute, nil)
	started := make(chan struct{})
	release := make(chan struct{})
	first := func(context.Context) (string, error) {
		close(started)
		<-release
		return "", context.Canceled
	}
	var calls atomic.Int32

	done := make(chan string)
	go func() { _, _ = c.Get(context.Background(), "a", first) }()
	<-started
	go func() {
		got, _ := c.Get(context.Background(), "a", counting(&calls, "mine", nil))
		done <- got
	}()
	time.Sleep(20 * time.Millisecond)
	close(release)

	if got := <-done; got != "mine" || calls.Load() != 1 {
		t.Fatalf("Get = %q, loads = %d", got, calls.Load())
	}
}

func TestNilCacheLoadsEveryTime(t *testing.T) {
	var c *Cache[string, string]
	var calls atomic.Int32
	for range 2 {
		if got, _ := c.Get(context.Background(), "a", counting(&calls, "v", nil)); got != "v" {
			t.Fatalf("Get = %q", got)
		}
	}
	c.Invalidate()
	if calls.Load() != 2 {
		t.Fatalf("loads = %d, want 2", calls.Load())
	}
}

// settle waits for the load of key that no caller waits for.
func settle[K comparable, V any](c *Cache[K, V], key K) {
	c.mu.Lock()
	f := c.flights[key]
	c.mu.Unlock()
	if f != nil {
		<-f.done
	}
}

func TestAStaleValueIsServedWhileOneLoadReplacesIt(t *testing.T) {
	clk := clock.NewFake(time.Unix(0, 0))
	c := New[string, string](5*time.Second, clk).ServeStale(15 * time.Second)
	var calls atomic.Int32
	ctx := context.Background()
	if _, err := c.Get(ctx, "a", counting(&calls, "one", nil)); err != nil {
		t.Fatal(err)
	}

	clk.Advance(6 * time.Second)
	started, release := make(chan struct{}), make(chan struct{})
	slow := func(context.Context) (string, error) {
		calls.Add(1)
		started <- struct{}{}
		<-release
		return "two", nil
	}
	for i := range 3 {
		// Nobody waits for the slow load.
		got, err := c.Get(ctx, "a", slow)
		if err != nil || got != "one" {
			t.Fatalf("while the value is replaced: Get = %q, %v", got, err)
		}
		if i == 0 {
			<-started
		}
	}
	select {
	case <-started:
		t.Fatal("a second load was started while the first ran")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	settle(c, "a")
	if calls.Load() != 2 {
		t.Fatalf("loads = %d, want the first and one replacement", calls.Load())
	}
	got, _ := c.Get(ctx, "a", counting(&calls, "three", nil))
	if got != "two" || calls.Load() != 2 {
		t.Fatalf("after the replacement: Get = %q, loads = %d", got, calls.Load())
	}
}

func TestAValueTooOldToServeIsLoadedAnew(t *testing.T) {
	clk := clock.NewFake(time.Unix(0, 0))
	c := New[string, string](5*time.Second, clk).ServeStale(15 * time.Second)
	var calls atomic.Int32
	ctx := context.Background()
	if _, err := c.Get(ctx, "a", counting(&calls, "one", nil)); err != nil {
		t.Fatal(err)
	}
	clk.Advance(20 * time.Second)
	got, err := c.Get(ctx, "a", counting(&calls, "two", nil))
	if err != nil || got != "two" {
		t.Fatalf("Get = %q, %v, want the caller to wait for a new value", got, err)
	}
}

func TestAReplacementOutlivesTheCallerThatStartedIt(t *testing.T) {
	clk := clock.NewFake(time.Unix(0, 0))
	c := New[string, string](5*time.Second, clk).ServeStale(15 * time.Second)
	var calls atomic.Int32
	if _, err := c.Get(context.Background(), "a", counting(&calls, "one", nil)); err != nil {
		t.Fatal(err)
	}
	clk.Advance(6 * time.Second)

	ctx, cancel := context.WithCancel(context.Background())
	left := make(chan struct{})
	if _, err := c.Get(ctx, "a", func(ctx context.Context) (string, error) {
		<-left
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return "two", nil
	}); err != nil {
		t.Fatal(err)
	}
	cancel() // the request that started the load is over
	close(left)
	settle(c, "a")
	if got, _ := c.Get(context.Background(), "a", counting(&calls, "three", nil)); got != "two" {
		t.Fatalf("Get = %q: the load ended with its caller", got)
	}
}

func TestAFailedReplacementLeavesTheStaleValue(t *testing.T) {
	clk := clock.NewFake(time.Unix(0, 0))
	c := New[string, string](5*time.Second, clk).ServeStale(15 * time.Second)
	var calls atomic.Int32
	ctx := context.Background()
	if _, err := c.Get(ctx, "a", counting(&calls, "one", nil)); err != nil {
		t.Fatal(err)
	}
	clk.Advance(6 * time.Second)
	for _, load := range []func(context.Context) (string, error){
		counting(&calls, "", errors.New("boom")),
		func(context.Context) (string, error) { panic("boom") },
	} {
		got, err := c.Get(ctx, "a", load)
		if err != nil || got != "one" {
			t.Fatalf("Get = %q, %v", got, err)
		}
		settle(c, "a")
	}
	// The next caller starts another replacement.
	if _, err := c.Get(ctx, "a", counting(&calls, "two", nil)); err != nil {
		t.Fatal(err)
	}
	settle(c, "a")
	if got, _ := c.Get(ctx, "a", counting(&calls, "three", nil)); got != "two" {
		t.Fatalf("Get = %q, want the value of the replacement that worked", got)
	}
}
