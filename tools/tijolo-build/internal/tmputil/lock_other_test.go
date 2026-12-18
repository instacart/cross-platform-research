//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package tmputil

import (
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUnsupported(t *testing.T) {
	t.Run("Write says it is not supported yet, and leaves nothing", func(t *testing.T) {
		dir := t.TempDir()

		err := Write(dir, func(io.Writer) error { return nil }, func(string) error { return nil })

		require.Error(t, err)
		assert.ErrorContains(t, err, "not supported on this system yet")
		entries, readErr := os.ReadDir(dir)
		require.NoError(t, readErr)
		assert.Empty(t, entries)
	})
}
