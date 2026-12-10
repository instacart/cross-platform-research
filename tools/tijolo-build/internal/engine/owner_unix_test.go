//go:build unix && !notest

package engine

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// noOwnerInfo is a FileInfo that does not say who owns the file.
type noOwnerInfo struct{ os.FileInfo }

func (noOwnerInfo) Sys() any { return nil }

func TestOwner(t *testing.T) {
	t.Run("fileOwner", func(t *testing.T) {
		t.Run("is the user that made the file", func(t *testing.T) {
			info, err := os.Stat(t.TempDir())
			require.NoError(t, err)

			uid, ok := fileOwner(info)

			assert.True(t, ok)
			assert.Equal(t, os.Getuid(), uid)
		})

		t.Run("says so when the system does not tell", func(t *testing.T) {
			info, err := os.Stat(t.TempDir())
			require.NoError(t, err)

			_, ok := fileOwner(noOwnerInfo{info})

			assert.False(t, ok)
		})
	})
}
