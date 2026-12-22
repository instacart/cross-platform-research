package store

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
)

// keyOf is the key of the bytes with the mode, deterministic.
func keyOf(data string, mode key.Mode) key.Key {
	return key.Key{Domain: key.Det, Mode: mode, Sum: sha256.Sum256([]byte(data))}
}

// readAll opens a blob and reads it.
func readAll(t *testing.T, s Store, k key.Key) string {
	t.Helper()
	r, err := s.Open(k)
	require.NoError(t, err)
	defer r.Close()
	data, err := io.ReadAll(r)
	require.NoError(t, err)
	return string(data)
}

// has says whether the store has the blob of k.
func has(t *testing.T, s Store, k key.Key) bool {
	t.Helper()
	ok, err := s.Has(k)
	require.NoError(t, err)
	return ok
}

// erroringReader gives some bytes and then fails.
type erroringReader struct{ sent bool }

func (r *erroringReader) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		return copy(p, "partial"), nil
	}
	return 0, errors.New("the reader failed")
}

// StoreContractTest runs what every Store must do, as subtests of t. newStore
// makes an empty store, a new one for each subtest.
func StoreContractTest(t *testing.T, newStore func(t *testing.T) Store) {
	t.Run("a stored blob is read back, for each kind of key", func(t *testing.T) {
		for _, mode := range []key.Mode{key.File, key.Exec, key.Fileset} {
			t.Run(mode.String(), func(t *testing.T) {
				s := newStore(t)
				k := keyOf("hello "+mode.String(), mode)

				require.NoError(t, s.Put(k, strings.NewReader("hello "+mode.String())))

				assert.Equal(t, "hello "+mode.String(), readAll(t, s, k))
				assert.True(t, has(t, s, k))
			})
		}
	})

	t.Run("an empty blob is stored", func(t *testing.T) {
		s := newStore(t)
		k := keyOf("", key.File)

		require.NoError(t, s.Put(k, strings.NewReader("")))

		assert.Equal(t, "", readAll(t, s, k))
	})

	t.Run("the same bytes with another mode are another blob", func(t *testing.T) {
		s := newStore(t)
		require.NoError(t, s.Put(keyOf("x", key.File), strings.NewReader("x")))

		assert.False(t, has(t, s, keyOf("x", key.Exec)), "the executable blob was not stored")
	})

	t.Run("storing what is there is not an error and keeps the bytes", func(t *testing.T) {
		s := newStore(t)
		k := keyOf("again", key.File)
		require.NoError(t, s.Put(k, strings.NewReader("again")))

		require.NoError(t, s.Put(k, strings.NewReader("again")))

		assert.Equal(t, "again", readAll(t, s, k))
	})

	t.Run("bytes that do not have the sum of the key are rejected, and nothing is stored", func(t *testing.T) {
		s := newStore(t)
		k := keyOf("what the key names", key.File)

		err := s.Put(k, strings.NewReader("something else"))

		assert.ErrorContains(t, err, "do not have the sum of "+k.String())
		assert.False(t, has(t, s, k))
	})

	t.Run("bytes that are wrong are rejected even when the blob is already there", func(t *testing.T) {
		s := newStore(t)
		k := keyOf("right", key.File)
		require.NoError(t, s.Put(k, strings.NewReader("right")))

		err := s.Put(k, strings.NewReader("wrong"))

		assert.ErrorContains(t, err, "do not have the sum of "+k.String())
		assert.Equal(t, "right", readAll(t, s, k), "the stored blob is untouched")
	})

	t.Run("an invalid key is rejected", func(t *testing.T) {
		s := newStore(t)

		err := s.Put(key.Key{}, strings.NewReader(""))

		assert.ErrorContains(t, err, "cannot store under the invalid key")
	})

	t.Run("a missing blob is not found, and Has says no", func(t *testing.T) {
		s := newStore(t)
		k := keyOf("never stored", key.File)

		_, err := s.Open(k)

		assert.ErrorIs(t, err, ErrNotFound)
		assert.ErrorContains(t, err, k.String())
		assert.False(t, has(t, s, k))
	})

	t.Run("a reader that fails stores nothing", func(t *testing.T) {
		s := newStore(t)
		k := keyOf("partial", key.File)

		err := s.Put(k, &erroringReader{})

		assert.ErrorContains(t, err, "the reader failed")
		assert.False(t, has(t, s, k))
	})

	t.Run("several writers of the same blob all succeed", func(t *testing.T) {
		s := newStore(t)
		data := strings.Repeat("shared bytes ", 1000)
		k := keyOf(data, key.File)

		var wg sync.WaitGroup
		errs := make(chan error, 16)
		for range 16 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs <- s.Put(k, bytes.NewReader([]byte(data)))
			}()
		}
		wg.Wait()
		close(errs)

		for err := range errs {
			require.NoError(t, err)
		}
		assert.Equal(t, data, readAll(t, s, k))
	})

	t.Run("Add stores the bytes and returns their key, for each kind of key", func(t *testing.T) {
		for _, mode := range []key.Mode{key.File, key.Exec, key.Fileset} {
			t.Run(mode.String(), func(t *testing.T) {
				s := newStore(t)

				k, err := s.Add(strings.NewReader("added "+mode.String()), mode)

				require.NoError(t, err)
				assert.Equal(t, keyOf("added "+mode.String(), mode), k, "the sha256 of the bytes, in the domain d")
				assert.Equal(t, "added "+mode.String(), readAll(t, s, k))
			})
		}
	})

	t.Run("Add of what is there is not an error and gives the same key", func(t *testing.T) {
		s := newStore(t)
		put := keyOf("again", key.File)
		require.NoError(t, s.Put(put, strings.NewReader("again")))

		first, err := s.Add(strings.NewReader("again"), key.File)
		require.NoError(t, err)
		second, err := s.Add(strings.NewReader("again"), key.File)
		require.NoError(t, err)

		assert.Equal(t, put, first)
		assert.Equal(t, put, second)
		assert.Equal(t, "again", readAll(t, s, put))
	})

	t.Run("Add of an empty blob, and of the same bytes with another mode", func(t *testing.T) {
		s := newStore(t)

		empty, err := s.Add(strings.NewReader(""), key.File)
		require.NoError(t, err)
		exec, err := s.Add(strings.NewReader(""), key.Exec)
		require.NoError(t, err)

		assert.Equal(t, keyOf("", key.File), empty)
		assert.NotEqual(t, empty, exec, "the mode is part of the key")
		assert.Equal(t, "", readAll(t, s, exec))
	})

	t.Run("Add rejects a mode that no key has", func(t *testing.T) {
		s := newStore(t)

		_, err := s.Add(strings.NewReader("x"), key.Mode(0))

		assert.ErrorContains(t, err, "cannot store bytes with the invalid mode")
	})

	t.Run("Add with a reader that fails stores nothing", func(t *testing.T) {
		s := newStore(t)

		_, err := s.Add(&erroringReader{}, key.File)

		assert.ErrorContains(t, err, "the reader failed")
		assert.False(t, has(t, s, keyOf("partial", key.File)))
	})
}
