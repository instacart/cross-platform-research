//go:build !notest

package store

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	. "github.com/instacart/go-testsetup/testsetup"
)

func TestSeal(t *testing.T) {
	root := Let(t, func(t *testing.T) string { return filepath.Join(t.TempDir(), "tree") })
	outside := Let(t, func(t *testing.T) string { return filepath.Join(t.TempDir(), "outside") })
	// The tree is root/{private/, shared/sub/, group/ (setgid), shared/rw, shared/ro}
	// and a link to a directory that is not in the tree. It is removed when the test
	// ends, whatever its modes.
	AddSetup(t, func(t *testing.T) {
		// Cleanups run last in first out, and the first call of root and outside makes
		// their temporary directories: this one has to come after, to run before.
		dirs := []string{root(), outside()}
		t.Cleanup(func() {
			for _, dir := range dirs {
				_ = RemoveAll(dir)
			}
		})
		require.NoError(t, os.Mkdir(root(), 0o755))
		require.NoError(t, os.Mkdir(filepath.Join(root(), "private"), 0o700))
		require.NoError(t, os.MkdirAll(filepath.Join(root(), "shared", "sub"), 0o755))
		require.NoError(t, os.Mkdir(filepath.Join(root(), "group"), 0o755))
		require.NoError(t, os.Chmod(filepath.Join(root(), "group"), 0o755|fs.ModeSetgid))
		if info, err := os.Stat(filepath.Join(root(), "group")); err != nil || info.Mode()&fs.ModeSetgid == 0 {
			t.Skip("setgid cannot be set here: the user is not in the group of the directory")
		}
		require.NoError(t, os.WriteFile(filepath.Join(root(), "shared", "rw"), []byte("x"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root(), "shared", "ro"), []byte("x"), 0o444))
		require.NoError(t, os.Mkdir(outside(), 0o755))
		require.NoError(t, os.Symlink(outside(), filepath.Join(root(), "link")))
	})
	mode := func(t *testing.T, path ...string) fs.FileMode {
		t.Helper()
		info, err := os.Stat(filepath.Join(path...))
		require.NoError(t, err)
		return info.Mode() & modeBits
	}

	t.Run("the directories are read-only, root included, and nothing else changes", func(t *testing.T) {
		RunSetup(t)

		require.NoError(t, Seal(t.Context(), root()))

		assert.Equal(t, fs.FileMode(0o555), mode(t, root()))
		assert.Equal(t, fs.FileMode(0o500), mode(t, root(), "private"), "the other bits stay")
		assert.Equal(t, fs.FileMode(0o555), mode(t, root(), "shared"))
		assert.Equal(t, fs.FileMode(0o555), mode(t, root(), "shared", "sub"))
		assert.Equal(t, 0o555|fs.ModeSetgid, mode(t, root(), "group"), "setgid stays")
		assert.Equal(t, fs.FileMode(0o644), mode(t, root(), "shared", "rw"), "a file is not changed")
		assert.Equal(t, fs.FileMode(0o444), mode(t, root(), "shared", "ro"))
		assert.Equal(t, fs.FileMode(0o755), mode(t, outside()), "a link is not followed")
	})

	t.Run("a tool cannot add or remove a file in a sealed tree, and RemoveAll removes it", func(t *testing.T) {
		RunSetup(t)
		require.NoError(t, Seal(t.Context(), root()))
		if os.Geteuid() != 0 { // root writes anywhere
			require.ErrorIs(t, os.WriteFile(filepath.Join(root(), "shared", "new"), []byte("x"), 0o644), fs.ErrPermission)
			require.ErrorIs(t, os.Remove(filepath.Join(root(), "shared", "rw")), fs.ErrPermission)
			require.Error(t, os.RemoveAll(root()), "os.RemoveAll cannot remove it")
		}

		require.NoError(t, RemoveAll(root()))

		assert.NoFileExists(t, root())
	})

	t.Run("a tree that is sealed already is not an error", func(t *testing.T) {
		RunSetup(t)
		require.NoError(t, Seal(t.Context(), root()))

		require.NoError(t, Seal(t.Context(), root()))

		assert.Equal(t, fs.FileMode(0o555), mode(t, root(), "shared"))
	})

	t.Run("a file or a link is not an error, and changes nothing", func(t *testing.T) {
		RunSetup(t)

		require.NoError(t, Seal(t.Context(), filepath.Join(root(), "shared", "rw")))
		require.NoError(t, Seal(t.Context(), filepath.Join(root(), "link")))

		assert.Equal(t, fs.FileMode(0o644), mode(t, root(), "shared", "rw"))
		assert.Equal(t, fs.FileMode(0o755), mode(t, outside()))
	})

	t.Run("a path that is not there is an error", func(t *testing.T) {
		RunSetup(t)

		err := Seal(t.Context(), filepath.Join(t.TempDir(), "nothing"))

		require.ErrorIs(t, err, fs.ErrNotExist)
	})

	t.Run("a cancelled context is an error that matches context.Canceled, and nothing is sealed", func(t *testing.T) {
		RunSetup(t)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		err := Seal(ctx, root())

		require.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, fs.FileMode(0o755), mode(t, root()))
	})

	t.Run("a directory that cannot be sealed is an error that names it", func(t *testing.T) {
		RunSetup(t)
		sealChmodErrHook.WithError(errors.New("no chmod here")).SetupInTest(t)

		err := Seal(t.Context(), root())

		require.ErrorContains(t, err, "cannot seal "+root())
		require.ErrorContains(t, err, "no chmod here")
	})

	t.Run("a tree is sealed in a directory that is moved, and not moved itself", func(t *testing.T) {
		RunSetup(t)
		parent := t.TempDir()
		sealed := filepath.Join(parent, "x", "sealed")
		require.NoError(t, os.MkdirAll(filepath.Join(sealed, "dir"), 0o755))
		t.Cleanup(func() { _ = RemoveAll(filepath.Join(parent, "y")) })
		require.NoError(t, Seal(t.Context(), sealed))

		// What is renamed is x, which is writable; sealed keeps its place inside it.
		require.NoError(t, os.Rename(filepath.Join(parent, "x"), filepath.Join(parent, "y")))

		assert.Equal(t, fs.FileMode(0o555), mode(t, parent, "y", "sealed"))
		assert.Equal(t, fs.FileMode(0o555), mode(t, parent, "y", "sealed", "dir"))
	})
}
