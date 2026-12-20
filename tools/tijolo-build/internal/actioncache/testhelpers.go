//go:build !notest

package actioncache

import "sync"

// FakeActionCache is an ActionCache for tests: it behaves like the real one, and
// gives a test more to look at. It is a real action cache underneath, which it
// passes everything to, and it remembers what was recorded through it, so that a
// test can ask what was recorded (Actions) without knowing where a cache keeps
// its records. It is safe to use from several goroutines: Puts are made one at a
// time, so Actions agrees with the cache about the last result of an action.
type FakeActionCache struct {
	ActionCache
	mu      sync.Mutex
	results map[ActionKey]Result
}

// NewFakeActionCache returns a fake that uses the action cache c underneath.
func NewFakeActionCache(c ActionCache) *FakeActionCache {
	return &FakeActionCache{ActionCache: c, results: map[ActionKey]Result{}}
}

// Put implements ActionCache: it records the result in c and, when that worked,
// remembers it.
func (r *FakeActionCache) Put(a ActionKey, res Result) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.ActionCache.Put(a, res); err != nil {
		return err
	}
	r.results[a] = res
	return nil
}

// Actions returns every action that was recorded through r, with its last
// result. It is a copy: changing it changes nothing in the cache.
func (r *FakeActionCache) Actions() map[ActionKey]Result {
	r.mu.Lock()
	defer r.mu.Unlock()
	copied := make(map[ActionKey]Result, len(r.results))
	for a, res := range r.results {
		copied[a] = res
	}
	return copied
}
