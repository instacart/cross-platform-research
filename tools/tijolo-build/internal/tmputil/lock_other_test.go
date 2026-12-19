//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package tmputil

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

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

	t.Run("RemoveDead says so too when it has a file to lock, and leaves it alone", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "old")
		require.NoError(t, os.WriteFile(path, []byte("x"), 0o644))

		removed, err := RemoveDead(dir, time.Now().Add(time.Hour), time.Minute)

		require.Error(t, err)
		assert.ErrorContains(t, err, "not supported on this system yet")
		assert.Zero(t, removed)
		assert.FileExists(t, path)
	})
}
