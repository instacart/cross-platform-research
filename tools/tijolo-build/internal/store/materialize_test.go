//go:build !notest

package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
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

// cancelOnOpen cancels a context when its n-th blob is opened (counting from 1),
// as a user does in the middle of a build, and records what was opened.
type cancelOnOpen struct {
	Store
	cancel context.CancelFunc
	n      int
	opened *[]key.Key
}

func (c cancelOnOpen) Open(k key.Key) (io.ReadCloser, error) {
	*c.opened = append(*c.opened, k)
	if len(*c.opened) == c.n {
		defer c.cancel()
	}
	return c.Store.Open(k)
}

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

	// putManifest stores a manifest of the entries and returns its key.
	putManifest := func(t *testing.T, entries map[string]key.Key) key.Key {
		t.Helper()
		m := manifest.Manifest{Entries: entries}
		data, err := m.Encode()
		require.NoError(t, err)
		k, err := m.Key()
		require.NoError(t, err)
		require.NoError(t, files().Put(k, bytes.NewReader(data)))
		return k
	}

	// describe lists what is under root: a file as "path mode", a directory as "path/".
	describe := func(t *testing.T, root string) []string {
		t.Helper()
		var lines []string
		require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			require.NoError(t, err)
			if path == root {
				return nil
			}
			info, err := d.Info()
			require.NoError(t, err)
			rel, err := filepath.Rel(root, path)
			require.NoError(t, err)
			if d.IsDir() {
				lines = append(lines, rel+"/") // the mode of a directory is the umask's
				return nil
			}
			lines = append(lines, rel+" "+fmt.Sprintf("%04o", info.Mode().Perm()))
			return nil
		}))
		return lines
	}

	t.Run("a store with files is linked, with the permissions of the blob", func(t *testing.T) {
		RunSetup(t)

		require.NoError(t, Materialize(t.Context(), files(), plain, dst(), Shared))

		assert.Equal(t, "hello", read(t))
		assert.True(t, sameFile(t, plain), "a hard link, not a copy")
		assert.Equal(t, fs.FileMode(0o444), mode(t))
	})

	t.Run("an executable blob is 0555", func(t *testing.T) {
		RunSetup(t)

		require.NoError(t, Materialize(t.Context(), files(), exec, dst(), Shared))

		assert.Equal(t, fs.FileMode(0o555), mode(t))
		assert.True(t, sameFile(t, exec))
	})

	t.Run("the link keeps the data when the store removes its name for it", func(t *testing.T) {
		RunSetup(t)
		require.NoError(t, Materialize(t.Context(), files(), plain, dst(), Shared))

		require.NoError(t, os.Remove(files().path(plain)))

		assert.Equal(t, "hello", read(t))
		ok, err := files().Has(plain)
		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("a fake over a store with files is linked too", func(t *testing.T) {
		RunSetup(t)

		require.NoError(t, Materialize(t.Context(), NewFakeStore(files()), plain, dst(), Shared))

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

				require.NoError(t, Materialize(t.Context(), newStore(), exec, out, Shared))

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

		require.NoError(t, Materialize(t.Context(), files(), plain, dst(), Shared))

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

				err := Materialize(t.Context(), newStore(), plain, out, Shared)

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

				err := Materialize(t.Context(), newStore(t), missing, out, Shared)

				require.ErrorIs(t, err, ErrNotFound)
				assert.NoFileExists(t, out)
			})
		}
	})

	t.Run("a directory for the file that is not there is an error, linked or copied", func(t *testing.T) {
		for name, newStore := range map[string]func() Store{"linked": func() Store { return files() }, "copied": func() Store { return noPaths{files()} }} {
			t.Run(name, func(t *testing.T) {
				RunSetup(t)

				err := Materialize(t.Context(), newStore(), plain, filepath.Join(t.TempDir(), "no", "dir", "out"), Shared)

				require.ErrorIs(t, err, fs.ErrNotExist)
				assert.NotErrorIs(t, err, ErrNotFound, "the blob is there")
			})
		}
	})

	t.Run("a key that is neither a file nor a fileset is an error, and nothing is made", func(t *testing.T) {
		RunSetup(t)

		err := Materialize(t.Context(), files(), key.Key{}, dst(), Shared)

		require.ErrorContains(t, err, "it is not the key of a file or a fileset")
		assert.NoFileExists(t, dst())
	})

	t.Run("another error from LocalPath is the error of Materialize", func(t *testing.T) {
		RunSetup(t)

		err := Materialize(t.Context(), pathStore{Store: files(), err: errors.New("the index is broken")}, plain, dst(), Shared)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "the index is broken")
		assert.NoFileExists(t, dst())
	})

	t.Run("a copy that fails leaves no file", func(t *testing.T) {
		RunSetup(t)

		err := Materialize(t.Context(), brokenStore{noPaths{files()}}, plain, dst(), Shared)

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

					require.NoError(t, Materialize(t.Context(), newStore(), k, out, Private))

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

			err := Materialize(t.Context(), files(), keyOf("missing", key.File), dst(), Private)

			require.ErrorIs(t, err, ErrNotFound)
			assert.NoFileExists(t, dst())
		})

		t.Run("a file that is there matches fs.ErrExist, and is not changed", func(t *testing.T) {
			RunSetup(t)
			require.NoError(t, os.WriteFile(dst(), []byte("mine"), 0o644))

			err := Materialize(t.Context(), files(), plain, dst(), Private)

			require.ErrorIs(t, err, fs.ErrExist)
			assert.Equal(t, "mine", read(t))
		})

		t.Run("a copy that fails leaves no file", func(t *testing.T) {
			RunSetup(t)

			err := Materialize(t.Context(), brokenStore{noPaths{files()}}, plain, dst(), Private)

			require.ErrorContains(t, err, "the disk went away")
			assert.NoFileExists(t, dst())
		})
	})

	t.Run("a sharing that is not known is an error, and nothing is made", func(t *testing.T) {
		RunSetup(t)

		err := Materialize(t.Context(), files(), plain, dst(), Sharing(7))

		require.ErrorContains(t, err, "unknown sharing 7")
		assert.NoFileExists(t, dst())
	})

	t.Run("a fileset", func(t *testing.T) {
		three := map[string]key.Key{"a": plain, "dir/b": exec, "dir/sub/c": plain}

		t.Run("the files are at their paths, linked", func(t *testing.T) {
			RunSetup(t)
			k := putManifest(t, three)

			require.NoError(t, Materialize(t.Context(), files(), k, dst(), Shared))

			assert.Equal(t, []string{"a 0444", "dir/", "dir/b 0555", "dir/sub/", "dir/sub/c 0444"}, describe(t, dst()))
			for path, k := range three {
				blob, err := os.Stat(files().path(k))
				require.NoError(t, err)
				out, err := os.Stat(filepath.Join(dst(), path))
				require.NoError(t, err)
				assert.True(t, os.SameFile(blob, out), path)
			}
			data, err := os.ReadFile(filepath.Join(dst(), "dir", "sub", "c"))
			require.NoError(t, err)
			assert.Equal(t, "hello", string(data))
		})

		t.Run("a private tree is copies that can be changed", func(t *testing.T) {
			RunSetup(t)
			k := putManifest(t, three)

			require.NoError(t, Materialize(t.Context(), files(), k, dst(), Private))

			assert.Equal(t, []string{"a 0644", "dir/", "dir/b 0755", "dir/sub/", "dir/sub/c 0644"}, describe(t, dst()))
			require.NoError(t, os.WriteFile(filepath.Join(dst(), "a"), []byte("changed"), 0o644))
			kept, err := os.ReadFile(files().path(plain))
			require.NoError(t, err)
			assert.Equal(t, "hello", string(kept), "the blob is not changed")
		})

		t.Run("a store with no files is copied, and read-only all the same", func(t *testing.T) {
			RunSetup(t)
			k := putManifest(t, three)

			require.NoError(t, Materialize(t.Context(), NewFakeStore(noPaths{files()}), k, dst(), Shared))

			assert.Equal(t, []string{"a 0444", "dir/", "dir/b 0555", "dir/sub/", "dir/sub/c 0444"}, describe(t, dst()))
			blob, err := os.Stat(files().path(plain))
			require.NoError(t, err)
			out, err := os.Stat(filepath.Join(dst(), "a"))
			require.NoError(t, err)
			assert.False(t, os.SameFile(blob, out), "a copy, not a link")
		})

		t.Run("an empty fileset is an empty directory", func(t *testing.T) {
			RunSetup(t)
			k := putManifest(t, map[string]key.Key{})

			require.NoError(t, Materialize(t.Context(), files(), k, dst(), Shared))

			assert.DirExists(t, dst())
			assert.Empty(t, describe(t, dst()))
		})

		t.Run("an empty directory that is there is filled", func(t *testing.T) {
			RunSetup(t)
			k := putManifest(t, three)
			require.NoError(t, os.Mkdir(dst(), 0o755))

			require.NoError(t, Materialize(t.Context(), files(), k, dst(), Shared))

			assert.Len(t, describe(t, dst()), 5)
		})

		t.Run("a directory with something in it, a link or a file matches fs.ErrExist and is not changed", func(t *testing.T) {
			k := func(t *testing.T) key.Key { return putManifest(t, three) }

			t.Run("a directory with a file in it", func(t *testing.T) {
				RunSetup(t)
				mk := k(t)
				require.NoError(t, os.Mkdir(dst(), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(dst(), "mine"), []byte("mine"), 0o644))

				err := Materialize(t.Context(), files(), mk, dst(), Shared)

				require.ErrorIs(t, err, fs.ErrExist)
				assert.Equal(t, []string{"mine 0644"}, describe(t, dst()))
			})

			t.Run("a link to an empty directory", func(t *testing.T) {
				RunSetup(t)
				mk := k(t)
				target := filepath.Join(t.TempDir(), "target")
				require.NoError(t, os.Mkdir(target, 0o755))
				require.NoError(t, os.Symlink(target, dst()))

				err := Materialize(t.Context(), files(), mk, dst(), Shared)

				require.ErrorIs(t, err, fs.ErrExist)
				assert.Empty(t, describe(t, target), "what the link points to is not filled")
			})

			t.Run("a file", func(t *testing.T) {
				RunSetup(t)
				mk := k(t)
				require.NoError(t, os.WriteFile(dst(), []byte("mine"), 0o644))

				err := Materialize(t.Context(), files(), mk, dst(), Shared)

				require.ErrorIs(t, err, fs.ErrExist)
				assert.Equal(t, "mine", read(t))
			})
		})

		t.Run("a directory in a directory that is not there is an error", func(t *testing.T) {
			RunSetup(t)
			k := putManifest(t, three)

			err := Materialize(t.Context(), files(), k, filepath.Join(t.TempDir(), "no", "dir", "out"), Shared)

			require.ErrorIs(t, err, fs.ErrNotExist)
			assert.NotErrorIs(t, err, ErrNotFound, "the manifest is there")
		})

		t.Run("a manifest that is not in the store matches ErrNotFound, and nothing is made", func(t *testing.T) {
			RunSetup(t)

			err := Materialize(t.Context(), files(), keyOf("missing", key.Fileset), dst(), Shared)

			require.ErrorIs(t, err, ErrNotFound)
			assert.NoFileExists(t, dst())
		})

		t.Run("a manifest that is not valid is an error, and nothing is made", func(t *testing.T) {
			RunSetup(t)
			k := keyOf("not a manifest", key.Fileset)
			require.NoError(t, files().Put(k, strings.NewReader("not a manifest")))

			err := Materialize(t.Context(), files(), k, dst(), Shared)

			require.ErrorContains(t, err, "the manifest "+k.String()+" in the store")
			assert.NoFileExists(t, dst())
		})

		t.Run("a manifest that cannot be read is an error, and nothing is made", func(t *testing.T) {
			RunSetup(t)

			err := Materialize(t.Context(), brokenStore{files()}, keyOf("x", key.Fileset), dst(), Shared)

			require.ErrorContains(t, err, "cannot read the manifest")
			require.ErrorContains(t, err, "the disk went away")
			assert.NoFileExists(t, dst())
		})

		t.Run("a file that is gone from the store matches ErrNotFound, and the files before it are left", func(t *testing.T) {
			RunSetup(t)
			k := putManifest(t, map[string]key.Key{"a": plain, "dir/b": keyOf("gone", key.File)})
			require.NoError(t, os.Mkdir(dst(), 0o755))

			err := Materialize(t.Context(), files(), k, dst(), Shared)

			require.ErrorIs(t, err, ErrNotFound)
			require.ErrorContains(t, err, "cannot materialize dir/b")
			// What was made stays for the caller to discard.
			assert.FileExists(t, filepath.Join(dst(), "a"))
			assert.DirExists(t, filepath.Join(dst(), "dir"))
		})

		t.Run("an entry that is the key of a fileset is an error, and nothing is made", func(t *testing.T) {
			RunSetup(t)
			k := putManifest(t, map[string]key.Key{"x": keyOf("{}", key.Fileset)})

			err := Materialize(t.Context(), files(), k, dst(), Shared)

			require.ErrorContains(t, err, "cannot materialize x: "+keyOf("{}", key.Fileset).String()+" is not the key of a file")
			assert.NoFileExists(t, dst())
		})

		t.Run("a directory that cannot be made is an error, and dst is left empty", func(t *testing.T) {
			RunSetup(t)
			k := putManifest(t, map[string]key.Key{strings.Repeat("a", 300) + "/f": plain})

			err := Materialize(t.Context(), files(), k, dst(), Shared)

			require.ErrorIs(t, err, syscall.ENAMETOOLONG)
			assert.Empty(t, describe(t, dst()))
		})

	})

	t.Run("a cancelled context is an error that matches context.Canceled", func(t *testing.T) {
		t.Run("before it starts, for a file", func(t *testing.T) {
			RunSetup(t)
			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			err := Materialize(ctx, files(), plain, dst(), Shared)

			require.ErrorIs(t, err, context.Canceled)
			assert.NoFileExists(t, dst())
		})

		t.Run("in the middle of a fileset, and the files before it are left", func(t *testing.T) {
			RunSetup(t)
			k := putManifest(t, map[string]key.Key{"a": plain, "b": exec})
			ctx, cancel := context.WithCancel(t.Context())
			var opened []key.Key

			// The manifest is the first blob opened and a is the second (a store with no
			// files copies), so a is made when the context is cancelled, and b is not.
			err := Materialize(ctx, cancelOnOpen{noPaths{files()}, cancel, 2, &opened}, k, dst(), Shared)

			require.ErrorIs(t, err, context.Canceled)
			assert.Equal(t, []key.Key{k, plain}, opened)
			assert.FileExists(t, filepath.Join(dst(), "a"))
			assert.NoFileExists(t, filepath.Join(dst(), "b"))
		})
	})
}
