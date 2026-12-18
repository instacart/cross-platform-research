//go:build !notest

package engine

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPrintOutputsKey(t *testing.T) {
	keyOf := func(t *testing.T, dir string) (string, error) {
		t.Helper()
		var out bytes.Buffer
		err := printOutputsKey(Options{Dir: dir, Stdout: &out}, "t")
		return out.String(), err
	}
	outputs := func(t *testing.T) (project, dir string) {
		t.Helper()
		project = t.TempDir()
		dir = filepath.Join(project, outDir, "t")
		require.NoError(t, os.MkdirAll(dir, 0o755))
		return project, dir
	}

	t.Run("prints the key of the files under tj-out/<target>, with their paths relative to it", func(t *testing.T) {
		project, dir := outputs(t)
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "d"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "d", "b"), []byte("hello"), 0o644))

		got, err := keyOf(t, project)

		require.NoError(t, err)
		assert.Regexp(t, `^d:040000:[0-9a-f]{64}\n$`, got)
	})

	t.Run("a target that left nothing has the key of the empty fileset", func(t *testing.T) {
		withDir, _ := outputs(t)
		without := t.TempDir()

		a, err := keyOf(t, withDir)
		require.NoError(t, err)
		b, err := keyOf(t, without)
		require.NoError(t, err)

		assert.Equal(t, "d:040000:6bb5d7d303a904057df9c5b5d54ec9b459b6d067ce50f36a362e9deefd625843\n", a)
		assert.Equal(t, a, b)
	})

	t.Run("a directory that cannot be looked at is an error, not an empty fileset", func(t *testing.T) {
		project := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(project, outDir), []byte("not a directory"), 0o644))

		got, err := keyOf(t, project)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "target t: cannot read its outputs")
		assert.Empty(t, got)
	})

	t.Run("a symlink among the outputs is an error that names the target", func(t *testing.T) {
		project, dir := outputs(t)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o644))
		if err := os.Symlink("f", filepath.Join(dir, "link")); err != nil {
			t.Skipf("this system cannot make a symlink: %v", err)
		}

		got, err := keyOf(t, project)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "target t: cannot read its outputs")
		assert.Contains(t, err.Error(), "link is not a regular file")
		assert.Empty(t, got)
	})

	t.Run("a file name that cannot be in a manifest is an error that names the target", func(t *testing.T) {
		project, dir := outputs(t)
		require.NoError(t, os.WriteFile(filepath.Join(dir, `a\b`), []byte("x"), 0o644))

		got, err := keyOf(t, project)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "target t: cannot make the key of its outputs")
		assert.Empty(t, got)
	})
}
