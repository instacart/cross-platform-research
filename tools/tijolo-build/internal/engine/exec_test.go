//go:build !notest

package engine

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	. "github.com/instacart/go-testsetup/testsetup"
)

func TestExec(t *testing.T) {
	dir := Let(t, func(t *testing.T) string { return t.TempDir() })
	var stdout, stderr bytes.Buffer
	AddSetup(t, func(t *testing.T) {
		stdout.Reset()
		stderr.Reset()
	})
	runExecTarget := func(command string) error {
		return runExec(context.Background(), Options{Dir: dir(), Stdout: &stdout, Stderr: &stderr},
			Target{Name: "t", Kind: "exec", Command: command})
	}

	t.Run("the command runs in the project directory and prints to the engine's streams", func(t *testing.T) {
		RunSetup(t)

		require.NoError(t, runExecTarget("echo out; echo err >&2; pwd > where"))

		assert.Equal(t, "out\n", stdout.String())
		assert.Equal(t, "err\n", stderr.String())
		where, err := os.ReadFile(filepath.Join(dir(), "where"))
		require.NoError(t, err)
		assert.Equal(t, dir()+"\n", string(where))
	})

	t.Run("a cancelled run does not wait for a command that keeps the streams open", func(t *testing.T) {
		RunSetup(t)
		waitDelayHook.WithValue(100 * time.Millisecond).SetupInTest(t)
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		start := time.Now()

		err := runExec(ctx, Options{Dir: dir(), Stdout: &stdout, Stderr: &stderr},
			Target{Name: "t", Kind: "exec", Command: "sleep 30; echo late"})

		require.Error(t, err)
		assert.Less(t, time.Since(start), 10*time.Second)
	})

	t.Run("a failing command is an error that names the target and keeps the exit code reachable", func(t *testing.T) {
		RunSetup(t)

		err := runExecTarget("exit 3")

		require.Error(t, err)
		assert.Equal(t, "target t failed: exit status 3", err.Error())
		var exitErr *exec.ExitError
		require.True(t, errors.As(err, &exitErr))
		assert.Equal(t, 3, exitErr.ExitCode())
	})
}
