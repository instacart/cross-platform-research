//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package tmputil

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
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
		assert.ErrorIs(t, err, errUnsupported)
		entries, readErr := os.ReadDir(dir)
		require.NoError(t, readErr)
		assert.Empty(t, entries)
	})

	t.Run("RemoveDead says so once when it has files to lock, and leaves them alone", func(t *testing.T) {
		dir := t.TempDir()
		paths := []string{filepath.Join(dir, "a"), filepath.Join(dir, "b")}
		for _, path := range paths {
			require.NoError(t, os.WriteFile(path, []byte("x"), 0o644))
		}

		removed, err := RemoveDead(dir, time.Now().Add(time.Hour), time.Minute, nil)

		require.Error(t, err)
		assert.ErrorIs(t, err, errUnsupported)
		assert.Equal(t, 1, strings.Count(err.Error(), "not supported on this system yet"), "said once, not for every file")
		assert.Zero(t, removed)
		for _, path := range paths {
			assert.FileExists(t, path)
		}
	})

	t.Run("WriteNamed says it is not supported yet, and leaves nothing", func(t *testing.T) {
		dir := t.TempDir()

		err := WriteNamed(context.Background(), dir, "app", time.Millisecond, nil, func(io.Writer) error { return nil }, func(string) error { return nil })

		require.Error(t, err)
		assert.ErrorIs(t, err, errUnsupported)
		entries, readErr := os.ReadDir(dir)
		require.NoError(t, readErr)
		assert.Empty(t, entries)
	})
}
