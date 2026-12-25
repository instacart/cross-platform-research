//go:build !notest

package store

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/instacart/go-testhooks/testhooks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
)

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

	t.Run("it does what every store does", func(t *testing.T) {
		StoreContractTest(t, func(t *testing.T) Store { return NewFiles(dir(t)) })
	})

	t.Run("LocalPath is the file of the blob, and a missing blob matches ErrNotFound", func(t *testing.T) {
		s := NewFiles(dir(t))
		k := keyOf("local", key.File)
		require.NoError(t, s.Put(k, strings.NewReader("local")))

		got, err := s.LocalPath(k)
		require.NoError(t, err)
		_, missing := s.LocalPath(keyOf("other", key.File))

		assert.Equal(t, s.path(k), got)
		assert.ErrorIs(t, missing, ErrNotFound)
	})

	t.Run("LocalPath reports a blob it cannot look at", func(t *testing.T) {
		root := dir(t)
		s := NewFiles(root)
		require.NoError(t, os.WriteFile(root, []byte("a file where the directory should be"), 0o644))

		_, err := s.LocalPath(keyOf("x", key.File))

		assert.ErrorIs(t, err, syscall.ENOTDIR)
		assert.NotErrorIs(t, err, ErrNotFound)
	})

	t.Run("TmpDir is where the writes are made", func(t *testing.T) {
		root := dir(t)

		assert.Equal(t, filepath.Join(root, "tmp"), NewFiles(root).TmpDir())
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

	t.Run("the domain is not part of the name of a blob", func(t *testing.T) {
		s := NewFiles(dir(t))
		plain := keyOf("x", key.File)
		require.NoError(t, s.Put(plain, strings.NewReader("x")))

		nondet := plain
		nondet.Domain = key.NonDet
		assert.True(t, has(t, s, nondet), "the bytes are the same whatever the domain")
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

	t.Run("a Put that is rejected, that fails, or that is made by several writers leaves nothing in tmp", func(t *testing.T) {
		data := strings.Repeat("shared bytes ", 1000)
		for _, c := range []struct {
			name    string
			put     func(s *Files) error
			wantErr bool
		}{
			{"bytes that do not have the sum", func(s *Files) error {
				return s.Put(keyOf("what the key names", key.File), strings.NewReader("something else"))
			}, true},
			{"a reader that fails", func(s *Files) error {
				return s.Put(keyOf("partial", key.File), &erroringReader{})
			}, true},
			{"several writers of the same blob", func(s *Files) error {
				var wg sync.WaitGroup
				errs := make(chan error, 16)
				for range 16 {
					wg.Add(1)
					go func() {
						defer wg.Done()
						errs <- s.Put(keyOf(data, key.File), bytes.NewReader([]byte(data)))
					}()
				}
				wg.Wait()
				close(errs)
				for err := range errs {
					if err != nil {
						return err
					}
				}
				return nil
			}, false},
		} {
			t.Run(c.name, func(t *testing.T) {
				root := dir(t)

				err := c.put(NewFiles(root))

				assert.Equal(t, c.wantErr, err != nil, "%v", err)
				assert.Empty(t, leftovers(t, root))
			})
		}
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

}
