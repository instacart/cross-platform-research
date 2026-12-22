//go:build !notest

package store

import (
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/instacart/go-merrors/merrors"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
)

// FakeStore is a Store for tests: it behaves like the real one, and gives a test
// more to look at. It is a real store underneath, which it passes everything to,
// and it remembers what was put through it, so that a test can ask what was put
// (Keys) without knowing where a store keeps its blobs. It is safe to use from
// several goroutines.
type FakeStore struct {
	Store
	mu   sync.Mutex
	keys map[key.Key]bool
}

// NewFakeStore returns a fake that uses the store s underneath.
func NewFakeStore(s Store) *FakeStore {
	return &FakeStore{Store: s, keys: map[key.Key]bool{}}
}

// Put implements Store: it stores the bytes in s and, when that worked,
// remembers the key.
func (f *FakeStore) Put(k key.Key, r io.Reader) error {
	if err := f.Store.Put(k, r); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys[k] = true
	return nil
}

// Add implements Store: it stores the bytes in s and, when that worked, remembers
// the key.
func (f *FakeStore) Add(r io.Reader, mode key.Mode) (key.Key, error) {
	k, err := f.Store.Add(r, mode)
	if err != nil {
		return key.Key{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys[k] = true
	return k, nil
}

// LocalPath implements Local: it is the path the store underneath gives, or
// ErrNoLocalPath when that store has no files.
func (f *FakeStore) LocalPath(k key.Key) (string, error) {
	l, ok := f.Store.(Local)
	if !ok {
		return "", merrors.Wrap(ErrNoLocalPath)
	}
	return l.LocalPath(k)
}

// Keys returns the key of every blob that was put through f, ordered by their
// text. It is a copy: changing it changes nothing in the store.
func (f *FakeStore) Keys() []key.Key {
	f.mu.Lock()
	defer f.mu.Unlock()
	keys := make([]key.Key, 0, len(f.keys))
	for k := range f.keys {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b key.Key) int {
		return strings.Compare(a.String(), b.String())
	})
	return keys
}
