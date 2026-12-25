//go:build !notest

package actioncache

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// failingCache is a cache whose Put fails.
type failingCache struct{ ActionCache }

func (failingCache) Put(ActionKey, Result) error { return errors.New("disk trouble") }

func TestFakeActionCache(t *testing.T) {
	newFiles := func(t *testing.T) *Files { return NewFiles(filepath.Join(t.TempDir(), "cache")) }

	t.Run("it does what every action cache does", func(t *testing.T) {
		ActionCacheContractTest(t, func(t *testing.T) ActionCache { return NewFakeActionCache(newFiles(t)) })
	})

	t.Run("Actions is empty for a cache with nothing recorded through it", func(t *testing.T) {
		assert.Empty(t, NewFakeActionCache(newFiles(t)).Actions())
	})

	t.Run("Actions lists every action recorded through it with its last result", func(t *testing.T) {
		r := NewFakeActionCache(newFiles(t))
		require.NoError(t, r.Put(action("a"), Result{Outputs: fileset("first")}))
		require.NoError(t, r.Put(action("a"), Result{Outputs: fileset("second")}))
		require.NoError(t, r.Put(action("b"), Result{Outputs: fileset("other")}))
		require.Error(t, r.Put(action("c"), Result{}), "a rejected result is not a record")

		assert.Equal(t, map[ActionKey]Result{
			action("a"): {Outputs: fileset("second")},
			action("b"): {Outputs: fileset("other")},
		}, r.Actions())
	})

	t.Run("a Put that fails is not remembered", func(t *testing.T) {
		r := NewFakeActionCache(failingCache{newFiles(t)})

		err := r.Put(action("a"), Result{Outputs: fileset("x")})

		assert.ErrorContains(t, err, "disk trouble")
		assert.Empty(t, r.Actions())
	})

	t.Run("Actions is a copy: changing it changes nothing in the cache", func(t *testing.T) {
		r := NewFakeActionCache(newFiles(t))
		require.NoError(t, r.Put(action("a"), Result{Outputs: fileset("x")}))

		got := r.Actions()
		delete(got, action("a"))
		got[action("b")] = Result{Outputs: fileset("y")}

		assert.Equal(t, map[ActionKey]Result{action("a"): {Outputs: fileset("x")}}, r.Actions())
	})
}
