//go:build !notest

package actioncache

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestActionKey(t *testing.T) {
	t.Run("assigning an ActionKey copies it: changing the copy does not change the original", func(t *testing.T) {
		// The fakes keep action keys, and rely on them being arrays, not slices.
		orig := ActionKey{1, 2, 3}
		want := ActionKey{1, 2, 3}

		copied := orig
		copied[0] = 9

		assert.Equal(t, want, orig)
	})
}
