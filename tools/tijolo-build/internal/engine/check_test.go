//go:build !notest

package engine

import (
	"bytes"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/actioncache"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
)

func TestCheck(t *testing.T) {
	action := actioncache.ActionKey{5}
	// made is a manifest of files, with their contents as the keys.
	made := func(files map[string]string) manifest.Manifest {
		m := manifest.Manifest{Entries: map[string]key.Key{}}
		for path, data := range files {
			m.Entries[path] = fileKey(data)
		}
		return m
	}
	var stderr bytes.Buffer
	// recorded makes a cache of the mode that already holds the outputs of the
	// action: its manifest is in the store and the action is recorded.
	recorded := func(t *testing.T, mode actionMode, earlier manifest.Manifest) (*cache, *actioncache.FakeActionCache) {
		t.Helper()
		stderr.Reset()
		s, actions := fakes(t)
		seed := newCache(s, actions, useActions)
		k, err := earlier.Key()
		require.NoError(t, err)
		data, err := earlier.Encode()
		require.NoError(t, err)
		require.NoError(t, s.Put(k, bytes.NewReader(data)))
		require.NoError(t, seed.record(action, earlier))
		return newCache(s, actions, mode), actions
	}

	t.Run("a nil cache, and a cache that does not check, check nothing", func(t *testing.T) {
		var none *cache
		assert.NoError(t, none.check(&stderr, "t", action, made(map[string]string{"a": "x"})))
		for _, mode := range []actionMode{useActions, skipActions} {
			c, _ := recorded(t, mode, made(map[string]string{"a": "old"}))

			assert.NoError(t, c.check(&stderr, "t", action, made(map[string]string{"a": "new"})))
			assert.Empty(t, stderr.String())
		}
	})

	t.Run("outputs that are the same as the record say so", func(t *testing.T) {
		c, _ := recorded(t, checkActions, made(map[string]string{"a": "x", "b": "y"}))

		require.NoError(t, c.check(&stderr, "t", action, made(map[string]string{"a": "x", "b": "y"})))

		assert.Equal(t, "tj: target t: same outputs as the last time this action ran\n", stderr.String())
	})

	t.Run("an action with no record has nothing to compare, and nothing is recorded", func(t *testing.T) {
		stderr.Reset()
		s, actions := fakes(t)
		c := newCache(s, actions, checkActions)

		require.NoError(t, c.check(&stderr, "t", action, made(map[string]string{"a": "x"})))

		assert.Equal(t, "tj: target t: no earlier record of this action: nothing to compare\n", stderr.String())
		assert.Empty(t, actions.Actions())
	})

	t.Run("outputs that differ fail, and name the files that differ", func(t *testing.T) {
		c, actions := recorded(t, checkActions, made(map[string]string{"same": "s", "changed": "old", "gone": "g"}))
		before := actions.Actions()
		now := made(map[string]string{"same": "s", "changed": "new", "added": "a"})

		err := c.check(&stderr, "t", action, now)

		require.Error(t, err)
		assert.ErrorContains(t, err, "target t is not deterministic: the same action made the outputs ")
		assert.ErrorContains(t, err, "\n  added: only in the new outputs\n  changed: the content or the mode changed\n  gone: only in the earlier outputs")
		assert.NotContains(t, err.Error(), "same:")
		assert.Equal(t, before, actions.Actions(), "the record is not changed")
	})

	t.Run("outputs that differ fail when the earlier outputs are no longer in the store, without the files", func(t *testing.T) {
		c, _ := recorded(t, checkActions, made(map[string]string{"a": "old"}))
		earlier, err := made(map[string]string{"a": "old"}).Key()
		require.NoError(t, err)
		c.store = flakyStore{Store: c.store, hide: func(k key.Key) bool { return k == earlier }}

		err = c.check(&stderr, "t", action, made(map[string]string{"a": "new"}))

		assert.ErrorContains(t, err, "target t is not deterministic")
		assert.ErrorContains(t, err, "the earlier outputs are no longer in the store, so the files that differ are not known")
	})

	t.Run("a record that cannot be read, and earlier outputs that cannot be read, are errors", func(t *testing.T) {
		c, actions := recorded(t, checkActions, made(map[string]string{"a": "old"}))
		earlier, err := made(map[string]string{"a": "old"}).Key()
		require.NoError(t, err)

		unreadable := newCache(c.store, failingActions{actions}, checkActions)
		err2 := unreadable.check(&stderr, "t", action, made(map[string]string{"a": "new"}))
		assert.ErrorContains(t, err2, "target t: cannot read the record of its action")
		assert.ErrorContains(t, err2, "the records are unreadable")

		c.store = flakyStore{Store: c.store, fail: func(k key.Key) error {
			if k == earlier {
				return errors.New("the disk is gone")
			}
			return nil
		}}
		err3 := c.check(&stderr, "t", action, made(map[string]string{"a": "new"}))
		assert.ErrorContains(t, err3, "target t: cannot read the earlier outputs of its action")
		assert.ErrorContains(t, err3, "the disk is gone")
	})

	t.Run("outputs that have no key are an error", func(t *testing.T) {
		c, _ := recorded(t, checkActions, made(map[string]string{"a": "old"}))

		err := c.check(&stderr, "t", action, manifest.Manifest{Entries: map[string]key.Key{`a\b`: fileKey("x")}})

		assert.ErrorContains(t, err, "target t: cannot make the key of its outputs")
	})

	t.Run("differences are ordered by path", func(t *testing.T) {
		got := differences(made(map[string]string{"b": "1", "d": "1"}), made(map[string]string{"a": "1", "b": "2", "c": "1"}))

		assert.Equal(t, []string{
			"a: only in the new outputs",
			"b: the content or the mode changed",
			"c: only in the new outputs",
			"d: only in the earlier outputs",
		}, got)
	})
}
