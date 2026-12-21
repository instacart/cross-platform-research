//go:build !notest

package store

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	. "github.com/instacart/go-testsetup/testsetup"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
)

// noPaths is a store that keeps its blobs wherever it likes: it is not Local.
type noPaths struct{ Store }

// pathStore is a Local store that says where a blob is without checking.
type pathStore struct {
	Store
	path string
	err  error
}

func (p pathStore) LocalPath(key.Key) (string, error) { return p.path, p.err }

// brokenReader is a reader that fails after some bytes.
type brokenReader struct{ done bool }

func (b *brokenReader) Read(p []byte) (int, error) {
	if b.done {
		return 0, errors.New("the disk went away")
	}
	b.done = true
	return copy(p, "some"), nil
}
func (b *brokenReader) Close() error { return nil }

// brokenStore opens blobs that fail while they are read.
type brokenStore struct{ Store }

func (brokenStore) Open(key.Key) (io.ReadCloser, error) { return &brokenReader{}, nil }

func TestMaterialize(t *testing.T) {
	files := Let(t, func(t *testing.T) *Files { return NewFiles(filepath.Join(t.TempDir(), "store")) })
	dst := Let(t, func(t *testing.T) string { return filepath.Join(t.TempDir(), "out") })
	plain := keyOf("hello", key.File)
	exec := keyOf("hello", key.Exec)
	AddSetup(t, func(t *testing.T) {
		require.NoError(t, files().Put(plain, strings.NewReader("hello")))
		require.NoError(t, files().Put(exec, strings.NewReader("hello")))
	})
	read := func(t *testing.T) string {
		t.Helper()
		data, err := os.ReadFile(dst())
		require.NoError(t, err)
		return string(data)
	}
	mode := func(t *testing.T) fs.FileMode {
		t.Helper()
		info, err := os.Stat(dst())
		require.NoError(t, err)
		return info.Mode().Perm()
	}
	sameFile := func(t *testing.T, k key.Key) bool {
		t.Helper()
		blob, err := os.Stat(files().path(k))
		require.NoError(t, err)
		out, err := os.Stat(dst())
		require.NoError(t, err)
		return os.SameFile(blob, out)
	}

	t.Run("a store with files is linked, with the permissions of the blob", func(t *testing.T) {
		RunSetup(t)

		require.NoError(t, Materialize(files(), plain, dst(), Shared))

		assert.Equal(t, "hello", read(t))
		assert.True(t, sameFile(t, plain), "a hard link, not a copy")
		assert.Equal(t, fs.FileMode(0o444), mode(t))
	})

	t.Run("an executable blob is 0555", func(t *testing.T) {
		RunSetup(t)

		require.NoError(t, Materialize(files(), exec, dst(), Shared))

		assert.Equal(t, fs.FileMode(0o555), mode(t))
		assert.True(t, sameFile(t, exec))
	})

	t.Run("the link keeps the data when the store removes its name for it", func(t *testing.T) {
		RunSetup(t)
		require.NoError(t, Materialize(files(), plain, dst(), Shared))

		require.NoError(t, os.Remove(files().path(plain)))

		assert.Equal(t, "hello", read(t))
		ok, err := files().Has(plain)
		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("a fake over a store with files is linked too", func(t *testing.T) {
		RunSetup(t)

		require.NoError(t, Materialize(NewFakeStore(files()), plain, dst(), Shared))

		assert.True(t, sameFile(t, plain))
	})

	t.Run("a store with no files is copied, with the permissions of the blob", func(t *testing.T) {
		for name, newStore := range map[string]func() Store{
			"a store that is not Local":       func() Store { return noPaths{files()} },
			"a fake over such a store":        func() Store { return NewFakeStore(noPaths{files()}) },
			"a Local that has no file for it": func() Store { return pathStore{Store: files(), err: ErrNoLocalPath} },
		} {
			t.Run(name, func(t *testing.T) {
				RunSetup(t)
				out := filepath.Join(t.TempDir(), "out")

				require.NoError(t, Materialize(newStore(), exec, out, Shared))

				data, err := os.ReadFile(out)
				require.NoError(t, err)
				assert.Equal(t, "hello", string(data))
				info, err := os.Stat(out)
				require.NoError(t, err)
				assert.Equal(t, fs.FileMode(0o555), info.Mode().Perm())
				blob, err := os.Stat(files().path(exec))
				require.NoError(t, err)
				assert.False(t, os.SameFile(blob, info), "a copy, not a link")
			})
		}
	})

	t.Run("a link that fails, as it does to another file system, is a copy", func(t *testing.T) {
		RunSetup(t)
		materializeLinkErrHook.WithError(&os.LinkError{Op: "link", Err: syscall.EXDEV}).SetupInTest(t)

		require.NoError(t, Materialize(files(), plain, dst(), Shared))

		assert.Equal(t, "hello", read(t))
		assert.False(t, sameFile(t, plain))
		assert.Equal(t, fs.FileMode(0o444), mode(t))
	})

	t.Run("a file that is there is an error that matches fs.ErrExist, and it is not changed", func(t *testing.T) {
		for name, newStore := range map[string]func() Store{"linked": func() Store { return files() }, "copied": func() Store { return noPaths{files()} }} {
			t.Run(name, func(t *testing.T) {
				RunSetup(t)
				out := filepath.Join(t.TempDir(), "out")
				require.NoError(t, os.WriteFile(out, []byte("mine"), 0o644))

				err := Materialize(newStore(), plain, out, Shared)

				require.ErrorIs(t, err, fs.ErrExist)
				data, rerr := os.ReadFile(out)
				require.NoError(t, rerr)
				assert.Equal(t, "mine", string(data))
			})
		}
	})

	t.Run("a blob that is not in the store matches ErrNotFound, and nothing is made", func(t *testing.T) {
		missing := keyOf("missing", key.File)
		for name, newStore := range map[string]func(t *testing.T) Store{
			"a store with files":    func(*testing.T) Store { return files() },
			"a store with no files": func(*testing.T) Store { return noPaths{files()} },
			"a blob that goes away between the path and the link": func(t *testing.T) Store {
				return pathStore{Store: files(), path: filepath.Join(t.TempDir(), "gone")}
			},
		} {
			t.Run(name, func(t *testing.T) {
				RunSetup(t)
				out := filepath.Join(t.TempDir(), "out")

				err := Materialize(newStore(t), missing, out, Shared)

				require.ErrorIs(t, err, ErrNotFound)
				assert.NoFileExists(t, out)
			})
		}
	})

	t.Run("a directory for the file that is not there is an error, linked or copied", func(t *testing.T) {
		for name, newStore := range map[string]func() Store{"linked": func() Store { return files() }, "copied": func() Store { return noPaths{files()} }} {
			t.Run(name, func(t *testing.T) {
				RunSetup(t)

				err := Materialize(newStore(), plain, filepath.Join(t.TempDir(), "no", "dir", "out"), Shared)

				require.ErrorIs(t, err, fs.ErrNotExist)
				assert.NotErrorIs(t, err, ErrNotFound, "the blob is there")
			})
		}
	})

	t.Run("the key of a fileset is an error, and nothing is made", func(t *testing.T) {
		RunSetup(t)

		err := Materialize(files(), keyOf("{}", key.Fileset), dst(), Shared)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "it is not the key of a file")
		assert.NoFileExists(t, dst())
	})

	t.Run("another error from LocalPath is the error of Materialize", func(t *testing.T) {
		RunSetup(t)

		err := Materialize(pathStore{Store: files(), err: errors.New("the index is broken")}, plain, dst(), Shared)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "the index is broken")
		assert.NoFileExists(t, dst())
	})

	t.Run("a copy that fails leaves no file", func(t *testing.T) {
		RunSetup(t)

		err := Materialize(brokenStore{noPaths{files()}}, plain, dst(), Shared)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "the disk went away")
		assert.Contains(t, err.Error(), "cannot copy")
		assert.NoFileExists(t, dst())
	})

	t.Run("a private file is a copy that can be changed, whatever the store", func(t *testing.T) {
		for name, newStore := range map[string]func() Store{
			"a store with files":    func() Store { return files() },
			"a fake over it":        func() Store { return NewFakeStore(files()) },
			"a store with no files": func() Store { return noPaths{files()} },
		} {
			for k, want := range map[key.Key]fs.FileMode{plain: 0o644, exec: 0o755} {
				t.Run(name+" "+k.Mode.String(), func(t *testing.T) {
					RunSetup(t)
					out := filepath.Join(t.TempDir(), "out")

					require.NoError(t, Materialize(newStore(), k, out, Private))

					info, err := os.Stat(out)
					require.NoError(t, err)
					assert.Equal(t, want, info.Mode().Perm())
					blob, err := os.Stat(files().path(k))
					require.NoError(t, err)
					assert.False(t, os.SameFile(blob, info), "a copy, not a link")
					require.NoError(t, os.WriteFile(out, []byte("changed"), want))
					kept, err := os.ReadFile(files().path(k))
					require.NoError(t, err)
					assert.Equal(t, "hello", string(kept), "the blob is not changed")
				})
			}
		}
	})

	t.Run("a private file gives the errors of a shared one", func(t *testing.T) {
		t.Run("a blob that is not in the store matches ErrNotFound, and nothing is made", func(t *testing.T) {
			RunSetup(t)

			err := Materialize(files(), keyOf("missing", key.File), dst(), Private)

			require.ErrorIs(t, err, ErrNotFound)
			assert.NoFileExists(t, dst())
		})

		t.Run("a file that is there matches fs.ErrExist, and is not changed", func(t *testing.T) {
			RunSetup(t)
			require.NoError(t, os.WriteFile(dst(), []byte("mine"), 0o644))

			err := Materialize(files(), plain, dst(), Private)

			require.ErrorIs(t, err, fs.ErrExist)
			assert.Equal(t, "mine", read(t))
		})

		t.Run("the key of a fileset is an error, and nothing is made", func(t *testing.T) {
			RunSetup(t)

			err := Materialize(files(), keyOf("{}", key.Fileset), dst(), Private)

			require.ErrorContains(t, err, "it is not the key of a file")
			assert.NoFileExists(t, dst())
		})

		t.Run("a copy that fails leaves no file", func(t *testing.T) {
			RunSetup(t)

			err := Materialize(brokenStore{noPaths{files()}}, plain, dst(), Private)

			require.ErrorContains(t, err, "the disk went away")
			assert.NoFileExists(t, dst())
		})
	})

	t.Run("a sharing that is not known is an error, and nothing is made", func(t *testing.T) {
		RunSetup(t)

		err := Materialize(files(), plain, dst(), Sharing(7))

		require.ErrorContains(t, err, "unknown sharing 7")
		assert.NoFileExists(t, dst())
	})
}
