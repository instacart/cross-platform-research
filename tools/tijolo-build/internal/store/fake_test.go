//go:build !notest

package store

import (
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
)

// failingStore is a store whose Put fails.
type failingStore struct{ Store }

func (failingStore) Put(key.Key, io.Reader) error { return errors.New("disk trouble") }

func (failingStore) Add(io.Reader, key.Mode) (key.Key, error) {
	return key.Key{}, errors.New("disk trouble")
}

func TestFakeStore(t *testing.T) {
	newFiles := func(t *testing.T) *Files { return NewFiles(filepath.Join(t.TempDir(), "store")) }

	t.Run("it does what every store does", func(t *testing.T) {
		StoreContractTest(t, func(t *testing.T) Store { return NewFakeStore(newFiles(t)) })
	})

	t.Run("LocalPath is the path of the store underneath, or ErrNoLocalPath when it has no files", func(t *testing.T) {
		files := newFiles(t)
		k := keyOf("p", key.File)
		require.NoError(t, files.Put(k, strings.NewReader("p")))

		got, err := NewFakeStore(files).LocalPath(k)
		_, noFiles := NewFakeStore(noPaths{files}).LocalPath(k)

		require.NoError(t, err)
		assert.Equal(t, files.path(k), got)
		assert.ErrorIs(t, noFiles, ErrNoLocalPath)
	})

	t.Run("Keys is empty for a store with nothing put through it", func(t *testing.T) {
		assert.Empty(t, NewFakeStore(newFiles(t)).Keys())
	})

	t.Run("Keys lists every blob put through it, once, in the order of their text", func(t *testing.T) {
		f := NewFakeStore(newFiles(t))
		a, b, c := keyOf("a", key.File), keyOf("b", key.Exec), keyOf("c", key.Fileset)
		for _, k := range []key.Key{c, a, b, a} {
			require.NoError(t, f.Put(k, strings.NewReader(map[key.Key]string{a: "a", b: "b", c: "c"}[k])))
		}
		require.Error(t, f.Put(keyOf("d", key.File), strings.NewReader("not d")), "a rejected blob is not a key")

		want := []key.Key{a, b, c}
		slices.SortFunc(want, func(x, y key.Key) int { return strings.Compare(x.String(), y.String()) })
		assert.Equal(t, want, f.Keys())
	})

	t.Run("Keys has the blobs that were added", func(t *testing.T) {
		f := NewFakeStore(newFiles(t))

		k, err := f.Add(strings.NewReader("added"), key.File)

		require.NoError(t, err)
		assert.Equal(t, []key.Key{k}, f.Keys())
	})

	t.Run("an Add that fails is not remembered", func(t *testing.T) {
		f := NewFakeStore(failingStore{newFiles(t)})

		_, err := f.Add(strings.NewReader("x"), key.File)

		assert.ErrorContains(t, err, "disk trouble")
		assert.Empty(t, f.Keys())
	})

	t.Run("a Put that fails is not remembered", func(t *testing.T) {
		f := NewFakeStore(failingStore{newFiles(t)})

		err := f.Put(keyOf("a", key.File), strings.NewReader("a"))

		assert.ErrorContains(t, err, "disk trouble")
		assert.Empty(t, f.Keys())
	})

	t.Run("Keys is a copy: changing it changes nothing in the store", func(t *testing.T) {
		f := NewFakeStore(newFiles(t))
		a := keyOf("a", key.File)
		require.NoError(t, f.Put(a, strings.NewReader("a")))

		got := f.Keys()
		got[0] = keyOf("other", key.File)

		assert.Equal(t, []key.Key{a}, f.Keys())
	})

	t.Run("several goroutines can put at once", func(t *testing.T) {
		f := NewFakeStore(newFiles(t))
		var wg sync.WaitGroup
		errs := make(chan error, 16)
		for i := range 16 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				word := strings.Repeat("x", i)
				errs <- f.Put(keyOf(word, key.File), strings.NewReader(word))
			}()
		}
		wg.Wait()
		close(errs)

		for err := range errs {
			require.NoError(t, err)
		}
		assert.Len(t, f.Keys(), 16)
	})
}
