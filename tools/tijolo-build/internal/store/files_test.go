//go:build !notest

package store

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/instacart/go-testhooks/testhooks"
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

// erroringReader gives some bytes and then fails.
type erroringReader struct{ sent bool }

func (r *erroringReader) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		return copy(p, "partial"), nil
	}
	return 0, errors.New("the reader failed")
}

func TestFiles(t *testing.T) {
	dir := func(t *testing.T) string { return filepath.Join(t.TempDir(), "store") }
	// leftovers lists what is in tmp/: it must be nothing.
	leftovers := func(t *testing.T, root string) []os.DirEntry {
		t.Helper()
		entries, err := os.ReadDir(filepath.Join(root, "tmp"))
		if os.IsNotExist(err) {
			return nil
		}
		require.NoError(t, err)
		return entries
	}

	t.Run("a stored blob is read back, for each kind of key", func(t *testing.T) {
		for _, mode := range []key.Mode{key.File, key.Exec, key.Fileset} {
			t.Run(mode.String(), func(t *testing.T) {
				s := NewFiles(dir(t))
				k := keyOf("hello "+mode.String(), mode)

				require.NoError(t, s.Put(k, strings.NewReader("hello "+mode.String())))

				assert.Equal(t, "hello "+mode.String(), readAll(t, s, k))
				has, err := s.Has(k)
				require.NoError(t, err)
				assert.True(t, has)
			})
		}
	})

	t.Run("TmpDir is where the writes are made", func(t *testing.T) {
		root := dir(t)

		assert.Equal(t, filepath.Join(root, "tmp"), NewFiles(root).TmpDir())
	})

	t.Run("an empty blob is stored", func(t *testing.T) {
		s := NewFiles(dir(t))
		k := keyOf("", key.File)

		require.NoError(t, s.Put(k, strings.NewReader("")))

		assert.Equal(t, "", readAll(t, s, k))
	})

	t.Run("a blob is the file blobs/<ab>/<hex>-<mode>, read-only, and executable only for an executable", func(t *testing.T) {
		root := dir(t)
		s := NewFiles(root)
		plain, exec := keyOf("same", key.File), keyOf("same", key.Exec)
		require.NoError(t, s.Put(plain, strings.NewReader("same")))
		require.NoError(t, s.Put(exec, strings.NewReader("same")))

		hex := "0967115f2813a3541eaef77de9d9d5773f1c0c04314b0bbfe4ff3b3b1c55b5d5" // sha256("same")
		for name, want := range map[string]os.FileMode{"100644": 0o444, "100755": 0o555} {
			info, err := os.Stat(filepath.Join(root, "blobs", hex[:2], hex+"-"+name))
			require.NoError(t, err, name)
			if os.PathSeparator == '/' {
				assert.Equal(t, want, info.Mode().Perm(), name)
			}
		}
		assert.Empty(t, leftovers(t, root))
	})

	t.Run("the same bytes with two modes are two blobs, and the domain is not part of the name", func(t *testing.T) {
		s := NewFiles(dir(t))
		plain, exec := keyOf("x", key.File), keyOf("x", key.Exec)
		require.NoError(t, s.Put(plain, strings.NewReader("x")))

		has, err := s.Has(exec)
		require.NoError(t, err)
		assert.False(t, has, "the executable blob was not stored")

		nondet := plain
		nondet.Domain = key.NonDet
		has, err = s.Has(nondet)
		require.NoError(t, err)
		assert.True(t, has, "the bytes are the same whatever the domain")
	})

	t.Run("storing what is there is not an error and keeps the file", func(t *testing.T) {
		root := dir(t)
		s := NewFiles(root)
		k := keyOf("again", key.File)
		require.NoError(t, s.Put(k, strings.NewReader("again")))
		before, err := os.Stat(s.path(k))
		require.NoError(t, err)

		require.NoError(t, s.Put(k, strings.NewReader("again")))

		after, err := os.Stat(s.path(k))
		require.NoError(t, err)
		assert.True(t, os.SameFile(before, after), "the same file, so a link to it stays a link to the blob")
		assert.Empty(t, leftovers(t, root))
	})

	t.Run("bytes that do not have the sum of the key are rejected, and nothing is stored or left", func(t *testing.T) {
		root := dir(t)
		s := NewFiles(root)
		k := keyOf("what the key names", key.File)

		err := s.Put(k, strings.NewReader("something else"))

		require.Error(t, err)
		assert.Contains(t, err.Error(), "do not have the sum of "+k.String())
		has, err := s.Has(k)
		require.NoError(t, err)
		assert.False(t, has)
		assert.Empty(t, leftovers(t, root))
	})

	t.Run("bytes that are wrong are rejected even when the blob is already there", func(t *testing.T) {
		s := NewFiles(dir(t))
		k := keyOf("right", key.File)
		require.NoError(t, s.Put(k, strings.NewReader("right")))

		err := s.Put(k, strings.NewReader("wrong"))

		require.Error(t, err)
		assert.Equal(t, "right", readAll(t, s, k), "the stored blob is untouched")
	})

	t.Run("an invalid key is rejected", func(t *testing.T) {
		s := NewFiles(dir(t))

		err := s.Put(key.Key{}, strings.NewReader(""))

		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid key")
	})

	t.Run("a missing blob is not found, and Has says no", func(t *testing.T) {
		s := NewFiles(dir(t))
		k := keyOf("never stored", key.File)

		_, err := s.Open(k)
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrNotFound)
		assert.Contains(t, err.Error(), k.String())

		has, err := s.Has(k)
		require.NoError(t, err)
		assert.False(t, has)
	})

	t.Run("a store that cannot be looked into is an error, not a missing blob", func(t *testing.T) {
		root := dir(t)
		require.NoError(t, os.MkdirAll(root, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "blobs"), []byte("x"), 0o644)) // a file where the directory goes
		s := NewFiles(root)
		k := keyOf("a", key.File)

		_, err := s.Open(k)
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrNotFound)

		_, err = s.Has(k)
		require.Error(t, err)
	})

	t.Run("a reader that fails stores nothing and leaves nothing", func(t *testing.T) {
		root := dir(t)
		s := NewFiles(root)

		err := s.Put(keyOf("partial", key.File), &erroringReader{})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "the reader failed")
		assert.Empty(t, leftovers(t, root))
	})

	t.Run("a store that cannot be written is an error", func(t *testing.T) {
		parent := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(parent, "file"), []byte("x"), 0o644))
		s := NewFiles(filepath.Join(parent, "file", "store")) // under a file

		require.Error(t, s.Put(keyOf("a", key.File), strings.NewReader("a")))
	})

	t.Run("a blobs directory that cannot be made is an error and leaves nothing", func(t *testing.T) {
		root := dir(t)
		require.NoError(t, os.MkdirAll(root, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "blobs"), []byte("x"), 0o644)) // a file where the directory goes
		s := NewFiles(root)

		err := s.Put(keyOf("a", key.File), strings.NewReader("a"))

		require.Error(t, err)
		assert.Empty(t, leftovers(t, root))
	})

	t.Run("a temporary file that cannot be made is an error", func(t *testing.T) {
		root := dir(t)
		tmp := filepath.Join(root, "tmp")
		require.NoError(t, os.MkdirAll(tmp, 0o755))
		require.NoError(t, os.Chmod(tmp, 0o555))
		t.Cleanup(func() { _ = os.Chmod(tmp, 0o755) })
		if f, err := os.Create(filepath.Join(tmp, "probe")); err == nil { // a user that can write anyway (root)
			f.Close()
			t.Skip("this user can write to a read-only directory")
		}
		s := NewFiles(root)

		require.Error(t, s.Put(keyOf("a", key.File), strings.NewReader("a")))
	})

	for name, hook := range map[string]interface {
		WithError(error) testhooks.WithSetup
	}{"chmod": chmodErrHook, "link": linkErrHook} {
		t.Run("a failing "+name+" stops the write and leaves nothing", func(t *testing.T) {
			root := dir(t)
			s := NewFiles(root)
			k := keyOf("a", key.File)
			hook.WithError(errors.New("disk trouble")).SetupInTest(t)

			err := s.Put(k, strings.NewReader("a"))

			require.Error(t, err)
			assert.Contains(t, err.Error(), "disk trouble")
			if name != "link" { // the hook replaces the error of a link that did happen
				has, err := s.Has(k)
				require.NoError(t, err)
				assert.False(t, has)
			}
			assert.Empty(t, leftovers(t, root))
		})
	}

	t.Run("several writers of the same blob all succeed", func(t *testing.T) {
		root := dir(t)
		s := NewFiles(root)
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
		assert.Empty(t, leftovers(t, root))
	})
}
