package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	. "github.com/instacart/go-testsetup/testsetup"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/actioncache"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/store"
)

// flakyStore is a store that hides, or fails on, the keys it is told about.
type flakyStore struct {
	store.Store
	hide func(key.Key) bool // Open says not found, and Has says no
	fail func(key.Key) error
	cut  func(key.Key) bool // Open gives a reader that fails
	gone func(key.Key) bool // Open says not found, and Has says yes: it went away after the lookup
}

// brokenReader fails on the first read.
type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, errors.New("the read failed") }
func (brokenReader) Close() error             { return nil }

func (f flakyStore) Open(k key.Key) (io.ReadCloser, error) {
	if f.fail != nil && f.fail(k) != nil {
		return nil, f.fail(k)
	}
	if f.hide != nil && f.hide(k) {
		return nil, store.ErrNotFound
	}
	if f.cut != nil && f.cut(k) {
		return brokenReader{}, nil
	}
	if f.gone != nil && f.gone(k) {
		return nil, store.ErrNotFound
	}
	return f.Store.Open(k)
}

func (f flakyStore) Has(k key.Key) (bool, error) {
	if f.fail != nil && f.fail(k) != nil {
		return false, f.fail(k)
	}
	if f.hide != nil && f.hide(k) {
		return false, nil
	}
	return f.Store.Has(k)
}

// plainFile is the key of a plain file with these bytes.
func plainFile(data string) key.Key {
	return key.Key{Domain: key.Det, Mode: key.File, Sum: sha256.Sum256([]byte(data))}
}

// failingActions is an action cache that fails to read.
type failingActions struct{ actioncache.ActionCache }

func (failingActions) Get(actioncache.ActionKey) (actioncache.Result, error) {
	return actioncache.Result{}, errors.New("the records are unreadable")
}

func TestRestore(t *testing.T) {
	// The outputs of an action: two files, one of them executable, in a directory
	// of their own.
	m := Let(t, func(t *testing.T) manifest.Manifest {
		tool := plainFile("#!/bin/sh\n")
		tool.Mode = key.Exec
		return manifest.Manifest{Entries: map[string]key.Key{"a.txt": plainFile("alpha"), "bin/tool": tool}}
	})
	action := Let(t, func(t *testing.T) actioncache.ActionKey { return actioncache.ActionKey{7} })
	// files and actions have those outputs and the action recorded. A test that
	// needs them to fail changes them with ModifyLet, before c is made from them.
	seeded := Let(t, func(t *testing.T) struct {
		files   store.Store
		actions actioncache.ActionCache
	} {
		src := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(src, "bin"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(src, "a.txt"), []byte("alpha"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(src, "bin", "tool"), []byte("#!/bin/sh\n"), 0o755))
		dir := t.TempDir()
		files, actions := store.NewFiles(filepath.Join(dir, "store")), actioncache.NewFiles(filepath.Join(dir, "actions"))
		seed := newCache(files, actions, useActions)
		_, kept, err := collect(files, src, "output", []string{"a.txt", "bin"}, nil, nil)
		require.NoError(t, err)
		want, err := m().Key()
		require.NoError(t, err)
		require.Equal(t, want, kept, "the manifest in the store is the one that is recorded")
		require.NoError(t, seed.record(action(), m()))
		return struct {
			files   store.Store
			actions actioncache.ActionCache
		}{files, actions}
	})
	files := Let(t, func(t *testing.T) store.Store { return seeded().files })
	actions := Let(t, func(t *testing.T) actioncache.ActionCache { return seeded().actions })
	mode := LetValue(t, useActions)
	c := Let(t, func(t *testing.T) *cache { return newCache(files(), actions(), mode()) })
	manifestKey := func(t *testing.T) key.Key {
		t.Helper()
		k, err := m().Key()
		require.NoError(t, err)
		return k
	}
	// emptyKey stores a manifest of no files and returns its key.
	emptyKey := func(t *testing.T) key.Key {
		t.Helper()
		empty := manifest.Manifest{Entries: map[string]key.Key{}}
		data, err := empty.Encode()
		require.NoError(t, err)
		k, err := empty.Key()
		require.NoError(t, err)
		require.NoError(t, files().Put(k, bytes.NewReader(data)))
		return k
	}
	// withStore wraps the store of c in a flakyStore built from the keys it needs.
	withStore := func(t *testing.T, build func(t *testing.T, real store.Store) store.Store) {
		ModifyLet(t, files, func(t *testing.T, super func() store.Store) store.Store {
			return build(t, super())
		})
	}

	t.Run("lookup finds the outputs of a recorded action", func(t *testing.T) {
		RunSetup(t)

		got, gotKey, ok, err := c().lookup(action())

		require.NoError(t, err)
		assert.True(t, ok)
		assert.Equal(t, m(), got)
		assert.Equal(t, manifestKey(t), gotKey, "the key of the manifest, to restore it by")
	})

	t.Run("lookup misses for an action that was never recorded", func(t *testing.T) {
		RunSetup(t)

		_, _, ok, err := c().lookup(actioncache.ActionKey{8})

		require.NoError(t, err)
		assert.False(t, ok)
	})

	for name, kind := range map[string]actionMode{"skips": skipActions, "checks": checkActions} {
		t.Run("lookup misses for a cache that "+name+" the actions, although the action is recorded", func(t *testing.T) {
			ModifyLetValue(t, mode, kind)
			RunSetup(t)

			_, _, ok, err := c().lookup(action())

			require.NoError(t, err)
			assert.False(t, ok)
		})
	}

	t.Run("lookup misses when the manifest is no longer in the store", func(t *testing.T) {
		withStore(t, func(t *testing.T, real store.Store) store.Store {
			return flakyStore{Store: real, hide: func(k key.Key) bool { return k == manifestKey(t) }}
		})
		RunSetup(t)

		_, _, ok, err := c().lookup(action())

		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("lookup misses when a file of the outputs is no longer in the store", func(t *testing.T) {
		withStore(t, func(t *testing.T, real store.Store) store.Store {
			return flakyStore{Store: real, hide: func(k key.Key) bool { return k == plainFile("alpha") }}
		})
		RunSetup(t)

		_, _, ok, err := c().lookup(action())

		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("lookup reports a record that cannot be read", func(t *testing.T) {
		ModifyLet(t, actions, func(t *testing.T, super func() actioncache.ActionCache) actioncache.ActionCache {
			return failingActions{super()}
		})
		RunSetup(t)

		_, _, ok, err := c().lookup(action())

		assert.ErrorContains(t, err, "the records are unreadable")
		assert.False(t, ok)
	})

	t.Run("lookup reports a store that fails to open the manifest, and says it was the manifest", func(t *testing.T) {
		withStore(t, func(t *testing.T, real store.Store) store.Store {
			return flakyStore{Store: real, fail: func(k key.Key) error {
				if k == manifestKey(t) {
					return errors.New("the disk is gone")
				}
				return nil
			}}
		})
		RunSetup(t)

		_, _, ok, err := c().lookup(action())

		assert.ErrorContains(t, err, "the disk is gone")
		assert.ErrorContains(t, err, "cannot open the manifest "+manifestKey(t).String())
		assert.False(t, ok)
	})

	t.Run("lookup reports a store that fails to say whether a file is there", func(t *testing.T) {
		withStore(t, func(t *testing.T, real store.Store) store.Store {
			return flakyStore{Store: real, fail: func(k key.Key) error {
				if k == plainFile("alpha") {
					return errors.New("cannot look")
				}
				return nil
			}}
		})
		RunSetup(t)

		_, _, ok, err := c().lookup(action())

		assert.ErrorContains(t, err, "cannot look")
		assert.False(t, ok)
	})

	t.Run("lookup reports a manifest that cannot be read to the end", func(t *testing.T) {
		withStore(t, func(t *testing.T, real store.Store) store.Store {
			return flakyStore{Store: real, cut: func(k key.Key) bool { return k == manifestKey(t) }}
		})
		RunSetup(t)

		_, _, ok, err := c().lookup(action())

		assert.ErrorContains(t, err, "the read failed")
		assert.False(t, ok)
	})

	t.Run("lookup reports a manifest in the store that is not a manifest", func(t *testing.T) {
		RunSetup(t)
		junk := []byte("this is not a manifest")
		jk := key.Key{Domain: key.Det, Mode: key.Fileset, Sum: sha256.Sum256(junk)}
		require.NoError(t, files().Put(jk, bytes.NewReader(junk)))
		other := actioncache.ActionKey{9}
		require.NoError(t, actions().Put(other, actioncache.Result{Outputs: jk}))

		_, _, ok, err := c().lookup(other)

		assert.ErrorContains(t, err, "the manifest "+jk.String()+" in the store")
		assert.False(t, ok)
	})

	t.Run("restoreOutputs writes the files at their paths, with the permissions of a plain file or an executable", func(t *testing.T) {
		RunSetup(t)
		dir := filepath.Join(t.TempDir(), "out")

		require.NoError(t, c().restoreOutputs(context.Background(), dir, manifestKey(t)))

		data, err := os.ReadFile(filepath.Join(dir, "a.txt"))
		require.NoError(t, err)
		assert.Equal(t, "alpha", string(data))
		plain, err := os.Stat(filepath.Join(dir, "a.txt"))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o644), plain.Mode().Perm())
		tool, err := os.Stat(filepath.Join(dir, "bin", "tool"))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o755), tool.Mode().Perm())
	})

	t.Run("restoreOutputs of no files makes an empty directory", func(t *testing.T) {
		RunSetup(t)
		dir := filepath.Join(t.TempDir(), "out")

		require.NoError(t, c().restoreOutputs(context.Background(), dir, emptyKey(t)))

		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		assert.Empty(t, entries)
	})

	t.Run("restoreOutputs says which file is no longer in the store", func(t *testing.T) {
		withStore(t, func(t *testing.T, real store.Store) store.Store {
			tool := m().Entries["bin/tool"]
			return flakyStore{Store: real, hide: func(k key.Key) bool { return k == tool }}
		})
		RunSetup(t)

		err := c().restoreOutputs(context.Background(), filepath.Join(t.TempDir(), "out"), manifestKey(t))

		assert.ErrorIs(t, err, store.ErrNotFound)
		assert.ErrorContains(t, err, "cannot materialize bin/tool")
	})

	t.Run("restoreOutputs does not fill a directory that has a file in it", func(t *testing.T) {
		RunSetup(t)
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("mine"), 0o644))

		err := c().restoreOutputs(context.Background(), dir, manifestKey(t))

		assert.ErrorIs(t, err, fs.ErrExist)
		data, readErr := os.ReadFile(filepath.Join(dir, "a.txt"))
		require.NoError(t, readErr)
		assert.Equal(t, "mine", string(data))
	})

	t.Run("restoreTarget puts the outputs in tj-out in place of the old ones", func(t *testing.T) {
		RunSetup(t)
		project := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(project, "tj-out", "t"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(project, "tj-out", "t", "old"), []byte("old"), 0o644))

		err := c().restoreTarget(context.Background(), io.Discard, project, "t", true, manifestKey(t))

		require.NoError(t, err)
		data, err := os.ReadFile(filepath.Join(project, "tj-out", "t", "bin", "tool"))
		require.NoError(t, err)
		assert.Equal(t, "#!/bin/sh\n", string(data))
		assert.NoFileExists(t, filepath.Join(project, "tj-out", "t", "old"))
		assert.Empty(t, stagingLeftovers(t, project), "the staging directory and the lock file are gone")
	})

	t.Run("restoreTarget of a target with no declared outputs leaves no tj-out directory for it", func(t *testing.T) {
		RunSetup(t)
		project := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(project, "tj-out", "t"), 0o755))

		err := c().restoreTarget(context.Background(), io.Discard, project, "t", false, key.Key{})

		require.NoError(t, err)
		assert.NoDirExists(t, filepath.Join(project, "tj-out", "t"))
	})

	t.Run("restoreTarget keeps the old outputs when a file is no longer in the store", func(t *testing.T) {
		withStore(t, func(t *testing.T, real store.Store) store.Store {
			return flakyStore{Store: real, hide: func(k key.Key) bool { return k == plainFile("alpha") }}
		})
		RunSetup(t)
		project := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(project, "tj-out", "t"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(project, "tj-out", "t", "old"), []byte("old"), 0o644))

		err := c().restoreTarget(context.Background(), io.Discard, project, "t", true, manifestKey(t))

		require.ErrorIs(t, err, store.ErrNotFound)
		assert.FileExists(t, filepath.Join(project, "tj-out", "t", "old"))
		assert.Empty(t, stagingLeftovers(t, project), "no staging directory and no lock file is left")
	})

	t.Run("restoreTarget reports a tj-out it cannot make", func(t *testing.T) {
		RunSetup(t)
		project := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(project, "tj-out"), []byte("x"), 0o644))

		err := c().restoreTarget(context.Background(), io.Discard, project, "t", true, manifestKey(t))

		require.Error(t, err)
	})

	t.Run("restoreOutputs stops when the context is done, and writes nothing more", func(t *testing.T) {
		RunSetup(t)
		dir := t.TempDir()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		err := c().restoreOutputs(ctx, dir, manifestKey(t))

		require.ErrorIs(t, err, context.Canceled)
		entries, readErr := os.ReadDir(dir)
		require.NoError(t, readErr)
		assert.Empty(t, entries)
	})
}
