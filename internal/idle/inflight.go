package idle

import "sync"

// InFlight counts, for each app, the requests koroku is forwarding to it
// right now. The zero value is ready to use.
type InFlight struct {
	mu sync.Mutex
	n  map[string]int
}

// Begin counts one request to the app named slug until done is called.
func (f *InFlight) Begin(slug string) (done func()) {
	f.mu.Lock()
	if f.n == nil {
		f.n = map[string]int{}
	}
	f.n[slug]++
	f.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			f.mu.Lock()
			if f.n[slug]--; f.n[slug] <= 0 {
				delete(f.n, slug)
			}
			f.mu.Unlock()
		})
	}
}

// Count is the number of requests to the app named slug that began and are
// not done.
func (f *InFlight) Count(slug string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.n[slug]
}
