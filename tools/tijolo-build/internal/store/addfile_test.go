//go:build !notest

package store

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/instacart/go-testhooks/testhooks"
	. "github.com/instacart/go-testsetup/testsetup"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
)

// watchedStore is a store that tells a test when it is asked, and can fail. It
// counts the calls of Put because what a test asks is that the store was not asked
// to write a blob it has: the store keeps no other trace of a write that did not
// happen.
type watchedStore struct {
	Store
	puts   int
	onHas  func() // called when Has is asked
	hasErr error
	putErr error
}

func (w *watchedStore) Has(k key.Key) (bool, error) {
	if w.onHas != nil {
		w.onHas()
	}
	if w.hasErr != nil {
		return false, w.hasErr
	}
	return w.Store.Has(k)
}

func (w *watchedStore) Put(k key.Key, r io.Reader) error {
	w.puts++
	if w.putErr != nil {
		return w.putErr
	}
	return w.Store.Put(k, r)
}

func TestAddFile(t *testing.T) {
	dir := Let(t, func(t *testing.T) string { return t.TempDir() })
	files := Let(t, func(t *testing.T) *watchedStore {
		return &watchedStore{Store: NewFiles(filepath.Join(t.TempDir(), "store"))}
	})
	file := func(name string) string { return filepath.Join(dir(), name) }
	put := func(t *testing.T, name, content string, mode os.FileMode) {
		t.Helper()
		require.NoError(t, os.WriteFile(file(name), []byte(content), mode))
		require.NoError(t, os.Chmod(file(name), mode)) // WriteFile applies the umask
	}

	t.Run("a file is stored, and its key is that of a plain file or an executable", func(t *testing.T) {
		RunSetup(t)
		put(t, "plain", "hello", 0o644)
		put(t, "tool", "#!/bin/sh\n", 0o750)

		plain, err := AddFile(files(), file("plain"))
		require.NoError(t, err)
		tool, err := AddFile(files(), file("tool"))
		require.NoError(t, err)

		assert.Equal(t, keyOf("hello", key.File), plain)
		assert.Equal(t, keyOf("#!/bin/sh\n", key.Exec), tool)
		assert.Equal(t, "hello", readAll(t, files(), plain))
		assert.Equal(t, "#!/bin/sh\n", readAll(t, files(), tool))
	})

	t.Run("a file that the store has is not put again", func(t *testing.T) {
		RunSetup(t)
		put(t, "f", "again", 0o644)
		first, err := AddFile(files(), file("f"))
		require.NoError(t, err)
		require.Equal(t, 1, files().puts)

		second, err := AddFile(files(), file("f"))

		require.NoError(t, err)
		assert.Equal(t, first, second)
		assert.Equal(t, 1, files().puts, "no second Put")
	})

	t.Run("a file that is not there, a directory and a link are errors naming the path", func(t *testing.T) {
		RunSetup(t)
		put(t, "f", "x", 0o644)
		require.NoError(t, os.Mkdir(file("d"), 0o755))
		require.NoError(t, os.Symlink("f", file("link")))

		for _, name := range []string{"missing", "d", "link"} {
			_, err := AddFile(files(), file(name))

			assert.ErrorContains(t, err, "cannot add "+file(name), name)
		}
		assert.Zero(t, files().puts)
	})

	t.Run("a file that cannot be read is an error", func(t *testing.T) {
		RunSetup(t)
		if os.Geteuid() == 0 {
			t.Skip("permissions do not apply to root")
		}
		put(t, "secret", "x", 0o000)

		_, err := AddFile(files(), file("secret"))

		require.ErrorIs(t, err, os.ErrPermission)
	})

	t.Run("a store that cannot say whether it has the blob is an error", func(t *testing.T) {
		RunSetup(t)
		put(t, "f", "x", 0o644)
		files().hasErr = errors.New("the index is unreadable")

		_, err := AddFile(files(), file("f"))

		assert.ErrorContains(t, err, "the index is unreadable")
		assert.ErrorContains(t, err, "cannot add "+file("f"))
	})

	t.Run("a path that is not clean is cleaned, and names the file", func(t *testing.T) {
		RunSetup(t)
		put(t, "f", "x", 0o644)

		k, err := AddFile(files(), file("f")+"/../f")
		require.NoError(t, err)
		again, err := AddFile(files(), file("f")+string(filepath.Separator))
		require.NoError(t, err)
		_, missing := AddFile(files(), file("missing")+"/../gone")

		assert.Equal(t, keyOf("x", key.File), k)
		assert.Equal(t, k, again)
		assert.ErrorContains(t, missing, "cannot add "+file("gone"), "the path as it is cleaned")
	})

	t.Run("a file that goes away after it was keyed is an error", func(t *testing.T) {
		RunSetup(t)
		put(t, "f", "x", 0o644)
		files().onHas = func() { require.NoError(t, os.Remove(file("f"))) }

		_, err := AddFile(files(), file("f"))

		require.ErrorIs(t, err, os.ErrNotExist)
		assert.Zero(t, files().puts)
	})

	t.Run("a file that changes after it was keyed is an error and stores nothing", func(t *testing.T) {
		RunSetup(t)
		put(t, "f", "before", 0o644)
		files().onHas = func() { put(t, "f", "after!", 0o644) }

		_, err := AddFile(files(), file("f"))

		assert.ErrorContains(t, err, "do not have the sum of")
		assert.False(t, has(t, files(), keyOf("before", key.File)))
		assert.False(t, has(t, files(), keyOf("after!", key.File)))
	})

	t.Run("a file that is replaced by a link after it was keyed is an error and stores nothing", func(t *testing.T) {
		RunSetup(t)
		put(t, "f", "x", 0o644)
		put(t, "same", "x", 0o644)
		files().onHas = func() {
			require.NoError(t, os.Remove(file("f")))
			require.NoError(t, os.Symlink("same", file("f")))
		}

		_, err := AddFile(files(), file("f"))

		assert.ErrorContains(t, err, "the file changed after its key was made")
		assert.Zero(t, files().puts)
	})

	t.Run("a look at the file that fails is an error", func(t *testing.T) {
		for name, hook := range map[string]interface {
			WithError(error) testhooks.WithSetup
		}{"the open file": addFileStatErrHook, "the name": addFileLstatErrHook} {
			t.Run(name, func(t *testing.T) {
				RunSetup(t)
				put(t, "f", "x", 0o644)
				hook.WithError(errors.New("no way to look")).SetupInTest(t)

				_, err := AddFile(files(), file("f"))

				assert.ErrorContains(t, err, "no way to look")
				assert.Zero(t, files().puts)
			})
		}
	})

	t.Run("a store that cannot put the blob is an error", func(t *testing.T) {
		RunSetup(t)
		put(t, "f", "x", 0o644)
		files().putErr = errors.New("disk trouble")

		_, err := AddFile(files(), file("f"))

		assert.ErrorContains(t, err, "disk trouble")
		assert.ErrorContains(t, err, "cannot add "+file("f"))
	})
}
