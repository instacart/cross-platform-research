//go:build !notest

package engine

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/instacart/go-testhooks/testhooks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	. "github.com/instacart/go-testsetup/testsetup"
)

// errInjector is what the test hooks for errors offer: the hook types of
// go-testhooks are not exported, so the tests name them by this interface.
type errInjector interface {
	WithError(fakeErr error) testhooks.WithSetup
}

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

	t.Run("a failure to stat, read or write is reported with the step that failed", func(t *testing.T) {
		hooks := map[string]struct {
			hook errInjector
			want string
		}{
			"stat":  {statErrHook, "cannot read a"},
			"read":  {readErrHook, "cannot read a"},
			"write": {writeErrHook, "cannot write b"},
		}
		for name, tc := range hooks {
			t.Run(name, func(t *testing.T) {
				RunSetup(t)
				write(t, "a", "x\n", 0o644)
				tc.hook.WithError(errors.New("io error")).SetupInTest(t)

				require.Equal(t, 1, run().ExitCode)
				assert.Contains(t, stderr.String(), tc.want)
				assert.Contains(t, stderr.String(), "io error")
			})
		}
	})
}
