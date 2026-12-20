package actioncache

import (
	"crypto/sha256"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
)

// action is an action key made from a word.
func action(word string) ActionKey { return sha256.Sum256([]byte(word)) }

// fileset is the key of a fileset made from a word.
func fileset(word string) key.Key {
	return key.Key{Domain: key.Det, Mode: key.Fileset, Sum: sha256.Sum256([]byte(word))}
}

// ActionCacheContractTest runs what every ActionCache must do, as subtests of t.
// newCache makes an empty cache, a new one for each subtest.
func ActionCacheContractTest(t *testing.T, newCache func(t *testing.T) ActionCache) {
	t.Run("a result is read back, for a deterministic and a non-deterministic fileset", func(t *testing.T) {
		for _, domain := range []key.Domain{key.Det, key.NonDet} {
			t.Run(string(domain), func(t *testing.T) {
				c := newCache(t)
				want := Result{Outputs: fileset("outputs")}
				want.Outputs.Domain = domain

				require.NoError(t, c.Put(action("a"), want))
				got, err := c.Get(action("a"))

				require.NoError(t, err)
				assert.Equal(t, want, got)
			})
		}
	})

	t.Run("an action without a record is not found", func(t *testing.T) {
		c := newCache(t)

		_, err := c.Get(action("never"))

		require.Error(t, err)
		assert.ErrorIs(t, err, ErrNotFound)
		assert.Contains(t, err.Error(), action("never").String())
	})

	t.Run("the last writer wins", func(t *testing.T) {
		c := newCache(t)
		require.NoError(t, c.Put(action("a"), Result{Outputs: fileset("first")}))
		require.NoError(t, c.Put(action("a"), Result{Outputs: fileset("second")}))

		got, err := c.Get(action("a"))

		require.NoError(t, err)
		assert.Equal(t, fileset("second"), got.Outputs)
	})

	t.Run("other actions are not affected", func(t *testing.T) {
		c := newCache(t)
		require.NoError(t, c.Put(action("a"), Result{Outputs: fileset("one")}))
		require.NoError(t, c.Put(action("b"), Result{Outputs: fileset("two")}))

		a, err := c.Get(action("a"))
		require.NoError(t, err)
		b, err := c.Get(action("b"))
		require.NoError(t, err)

		assert.Equal(t, fileset("one"), a.Outputs)
		assert.Equal(t, fileset("two"), b.Outputs)
	})

	t.Run("a result that is not the key of a fileset is rejected and nothing is recorded", func(t *testing.T) {
		for name, k := range map[string]key.Key{
			"a file":  {Domain: key.Det, Mode: key.File},
			"invalid": {},
		} {
			t.Run(name, func(t *testing.T) {
				c := newCache(t)

				err := c.Put(action("a"), Result{Outputs: k})

				require.Error(t, err)
				assert.Contains(t, err.Error(), "must be the key of a fileset")
				_, getErr := c.Get(action("a"))
				assert.ErrorIs(t, getErr, ErrNotFound)
			})
		}
	})

	t.Run("a rejected result leaves the old record", func(t *testing.T) {
		c := newCache(t)
		require.NoError(t, c.Put(action("a"), Result{Outputs: fileset("old")}))

		require.Error(t, c.Put(action("a"), Result{Outputs: key.Key{}}))

		got, err := c.Get(action("a"))
		require.NoError(t, err)
		assert.Equal(t, fileset("old"), got.Outputs)
	})

	t.Run("several writers of the same action all succeed, and the record is one of theirs", func(t *testing.T) {
		c := newCache(t)
		var wg sync.WaitGroup
		errs := make(chan error, 16)
		for i := range 16 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs <- c.Put(action("a"), Result{Outputs: fileset(strings.Repeat("x", i))})
			}()
		}
		wg.Wait()
		close(errs)

		for err := range errs {
			require.NoError(t, err)
		}
		got, err := c.Get(action("a"))
		require.NoError(t, err)
		assert.True(t, got.Outputs.Valid() && got.Outputs.Mode.IsFileset())
	})
}
