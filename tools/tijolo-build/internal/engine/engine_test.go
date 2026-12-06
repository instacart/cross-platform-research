package engine

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	. "github.com/instacart/go-testsetup/testsetup"
)

func TestRun(t *testing.T) {
	dir := Let(t, func(t *testing.T) string { return t.TempDir() })
	var stdout, stderr bytes.Buffer
	AddSetup(t, func(t *testing.T) {
		stdout.Reset()
		stderr.Reset()
	})
	run := func() Result {
		return Run(context.Background(), Options{Dir: dir(), Stdout: &stdout, Stderr: &stderr})
	}
	write := func(t *testing.T, name, content string, mode os.FileMode) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir(), name), []byte(content), mode))
	}
	read := func(t *testing.T, name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir(), name))
		require.NoError(t, err)
		return string(data)
	}

	t.Run("copies a to b", func(t *testing.T) {
		RunSetup(t)
		write(t, "a", "some content\n", 0o644)

		require.Equal(t, 0, run().ExitCode, "stderr: %q", stderr.String())
		assert.Equal(t, "some content\n", read(t, "b"))
		assert.Equal(t, "some content\n", read(t, "a"))
	})

	t.Run("replaces an existing b", func(t *testing.T) {
		RunSetup(t)
		write(t, "a", "new\n", 0o755)
		write(t, "b", "old content that is longer\n", 0o600)

		require.Equal(t, 0, run().ExitCode, "stderr: %q", stderr.String())
		assert.Equal(t, "new\n", read(t, "b"))
	})

	t.Run("a missing a fails and says so", func(t *testing.T) {
		RunSetup(t)

		assert.Equal(t, 1, run().ExitCode)
		assert.Contains(t, stderr.String(), "cannot read a")
		assert.NoFileExists(t, filepath.Join(dir(), "b"))
	})
}
