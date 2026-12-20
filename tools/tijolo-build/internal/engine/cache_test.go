//go:build !notest

package engine

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/actioncache"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/store"
)

// failingStore is a store whose Put fails for the keys it is told to fail on.
type failingStore struct {
	store.Store
	fail func(key.Key) bool
}

func (f failingStore) Put(k key.Key, r io.Reader) error {
	if f.fail(k) {
		return errors.New("store is full")
	}
	return f.Store.Put(k, r)
}

// fileKey is the key of a plain file with these bytes.
func fileKey(data string) key.Key {
	return key.Key{Domain: key.Det, Mode: key.File, Sum: sha256.Sum256([]byte(data))}
}

// needCleanup skips the test on a system where leftovers are not cleaned up (the
// files cannot be locked there, and the cleanup removes nothing).
func needCleanup(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("leftovers are not cleaned up on this system")
	}
}

func TestCache(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

	t.Run("no directory means no cache", func(t *testing.T) {
		assert.Nil(t, openCache("" /* noActions= */, false, io.Discard, now))
	})

	t.Run("a cache that is nil keeps nothing", func(t *testing.T) {
		var c *cache

		assert.NoError(t, c.keepOutputs(t.TempDir(), manifest.Manifest{Entries: map[string]key.Key{"missing": fileKey("x")}}))
	})

	t.Run("opening removes the leftovers of writers that were killed, in the store and in the action cache, and only those", func(t *testing.T) {
		needCleanup(t)
		dir := t.TempDir()
		for _, sub := range []string{"store", "actions"} {
			tmp := filepath.Join(dir, sub, "tmp")
			require.NoError(t, os.MkdirAll(tmp, 0o755))
			for name, age := range map[string]time.Duration{"old": time.Hour, "live": 10 * time.Second} {
				path := filepath.Join(tmp, name)
				require.NoError(t, os.WriteFile(path, []byte("x"), 0o644))
				require.NoError(t, os.Chtimes(path, now.Add(-age), now.Add(-age)))
			}
		}
		var stderr bytes.Buffer

		c := openCache(dir /* noActions= */, false, &stderr, now)

		require.NotNil(t, c)
		for _, sub := range []string{"store", "actions"} {
			assert.NoFileExists(t, filepath.Join(dir, sub, "tmp", "old"), sub)
			assert.FileExists(t, filepath.Join(dir, sub, "tmp", "live"), sub)
		}
		assert.Empty(t, stderr.String())
	})

	t.Run("a cache can be opened without the actions", func(t *testing.T) {
		assert.True(t, openCache(t.TempDir() /* noActions= */, true, io.Discard, now).noActions)
		assert.False(t, openCache(t.TempDir() /* noActions= */, false, io.Discard, now).noActions)
	})

	t.Run("a failing cleanup is said on stderr and does not stop the cache or the other cleanup", func(t *testing.T) {
		dir := t.TempDir()
		removeDeadErrHook.WithError(errors.New("disk trouble")).SetupInTest(t)
		var stderr bytes.Buffer

		c := openCache(dir /* noActions= */, false, &stderr, now)

		require.NotNil(t, c)
		assert.Contains(t, stderr.String(), "tj: cannot clean up "+filepath.Join(dir, "store", "tmp"))
		assert.Contains(t, stderr.String(), "tj: cannot clean up "+filepath.Join(dir, "actions", "tmp"))
	})

	t.Run("a cache that is nil records nothing", func(t *testing.T) {
		var c *cache

		assert.NoError(t, c.record(actioncache.ActionKey{}, manifest.Manifest{Entries: map[string]key.Key{"a\\b": fileKey("x")}}))
	})

	t.Run("a cache that does not use the actions records nothing", func(t *testing.T) {
		c := &cache{actions: actioncache.NewFiles(filepath.Join(t.TempDir(), "actions")), noActions: true}
		a := actioncache.ActionKey{1}

		require.NoError(t, c.record(a, manifest.Manifest{Entries: map[string]key.Key{"a.txt": fileKey("alpha")}}))

		_, err := c.actions.Get(a)
		assert.ErrorIs(t, err, actioncache.ErrNotFound)
	})

	t.Run("record remembers the key of the outputs for the action", func(t *testing.T) {
		c := &cache{actions: actioncache.NewFiles(filepath.Join(t.TempDir(), "actions"))}
		m := manifest.Manifest{Entries: map[string]key.Key{"a.txt": fileKey("alpha")}}
		a := actioncache.ActionKey{1, 2, 3}

		require.NoError(t, c.record(a, m))

		got, err := c.actions.Get(a)
		require.NoError(t, err)
		want, err := m.Key()
		require.NoError(t, err)
		assert.Equal(t, want, got.Outputs)
	})

	t.Run("record reports outputs that have no key", func(t *testing.T) {
		c := &cache{actions: actioncache.NewFiles(filepath.Join(t.TempDir(), "actions"))}
		bad := manifest.Manifest{Entries: map[string]key.Key{`a\b`: fileKey("x")}}

		err := c.record(actioncache.ActionKey{1}, bad)

		assert.Error(t, err)
		_, getErr := c.actions.Get(actioncache.ActionKey{1})
		assert.ErrorIs(t, getErr, actioncache.ErrNotFound)
	})

	t.Run("keepOutputs puts the files and the manifest in the store", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "d"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("alpha"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "d", "b.txt"), []byte("beta"), 0o644))
		m := manifest.Manifest{Entries: map[string]key.Key{"a.txt": fileKey("alpha"), "d/b.txt": fileKey("beta")}}
		c := &cache{store: store.NewFiles(filepath.Join(t.TempDir(), "store"))}

		require.NoError(t, c.keepOutputs(dir, m))

		for _, k := range m.Entries {
			has, err := c.store.Has(k)
			require.NoError(t, err)
			assert.True(t, has, k.String())
		}
		mk, err := m.Key()
		require.NoError(t, err)
		r, err := c.store.Open(mk)
		require.NoError(t, err)
		defer r.Close()
		got, err := io.ReadAll(r)
		require.NoError(t, err)
		want, err := m.Encode()
		require.NoError(t, err)
		assert.Equal(t, want, got, "the manifest is in the store as its canonical bytes")
	})

	t.Run("keepOutputs reports what it cannot keep", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("alpha"), 0o644))
		m := manifest.Manifest{Entries: map[string]key.Key{"a.txt": fileKey("alpha")}}
		mk, err := m.Key()
		require.NoError(t, err)

		for name, tc := range map[string]struct {
			fail func(key.Key) bool
			m    manifest.Manifest
			want string
			file string // a file to make in dir first, by this name
		}{
			"a file":                     {func(k key.Key) bool { return k == fileKey("alpha") }, m, "cannot keep a.txt", ""},
			"the manifest":               {func(k key.Key) bool { return k == mk }, m, "cannot keep the manifest of its outputs", ""},
			"a file that is gone":        {func(key.Key) bool { return false }, manifest.Manifest{Entries: map[string]key.Key{"gone.txt": fileKey("x")}}, "gone.txt", ""},
			"a manifest that has no key": {func(key.Key) bool { return false }, manifest.Manifest{Entries: map[string]key.Key{`a\b`: fileKey("x")}}, "path", `a\b`},
		} {
			t.Run(name, func(t *testing.T) {
				if tc.file != "" {
					if runtime.GOOS == "windows" {
						t.Skip("a backslash is a separator there, so the file cannot be made")
					}
					require.NoError(t, os.WriteFile(filepath.Join(dir, tc.file), []byte("x"), 0o644))
				}
				c := &cache{store: failingStore{Store: store.NewFiles(filepath.Join(t.TempDir(), "store")), fail: tc.fail}}

				err := c.keepOutputs(dir, tc.m)

				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.want)
			})
		}
	})
}
