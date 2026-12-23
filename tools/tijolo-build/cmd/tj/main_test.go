//go:build !notest

package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	. "github.com/instacart/go-testsetup/testsetup"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/engine"
)

func TestTj(t *testing.T) {
	runCode := LetValue(t, 0)
	var gotOptions *engine.Options
	var exitCodes []int
	AddSetup(t, func(t *testing.T) {
		gotOptions, exitCodes = nil, nil
		runHook.WithValue(func(_ context.Context, o engine.Options) engine.Result {
			gotOptions = &o
			return engine.Result{ExitCode: runCode()}
		}).SetupInTest(t)
		exitHook.WithValue(func(code int) { exitCodes = append(exitCodes, code) }).SetupInTest(t)
	})

	t.Run("runs the engine in the current directory and exits with its code", func(t *testing.T) {
		RunSetup(t)

		main()

		require.NotNil(t, gotOptions)
		assert.Equal(t, ".", gotOptions.Dir)
		assert.Equal(t, os.Args[1:], gotOptions.Args)
		assert.Equal(t, environ(os.Environ()), gotOptions.Env)
		assert.Equal(t, os.TempDir(), gotOptions.TempDir)
		assert.Same(t, os.Stdout, gotOptions.Stdout)
		assert.Same(t, os.Stderr, gotOptions.Stderr)
		assert.Equal(t, []int{0}, exitCodes)
	})

	t.Run("environ turns the list of the process into a map, the last value of a name winning", func(t *testing.T) {
		RunSetup(t)

		got := environ([]string{"A=1", "B=x=y", "A=last", "C=", "=ignored", "D"})

		assert.Equal(t, map[string]string{"A": "last", "B": "x=y", "C": "", "D": ""}, got)
		assert.Empty(t, environ(nil))
	})

	t.Run("the cache is in the cache directory of the user", func(t *testing.T) {
		RunSetup(t)
		t.Setenv("XDG_CACHE_HOME", t.TempDir())
		userCache, err := os.UserCacheDir() // where it is depends on the system
		require.NoError(t, err)

		main()

		require.NotNil(t, gotOptions)
		assert.Equal(t, filepath.Join(userCache, "tijolo-build"), gotOptions.CacheDir)
	})

	t.Run("without a cache directory it does not run, and says so", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("the cache directory does not come from the home directory there")
		}
		RunSetup(t)
		t.Setenv("XDG_CACHE_HOME", "")
		t.Setenv("HOME", "")

		_, err := cacheDir()

		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot find the cache directory (set XDG_CACHE_HOME)")
	})

	t.Run("main exits with 1, and does not run the engine, when there is no cache directory", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("the cache directory does not come from the home directory there")
		}
		RunSetup(t)
		t.Setenv("XDG_CACHE_HOME", "")
		t.Setenv("HOME", "")

		main()

		assert.Nil(t, gotOptions, "the engine did not run")
		assert.Equal(t, []int{1}, exitCodes)
	})

	t.Run("passes a failing exit code of the engine to the process", func(t *testing.T) {
		ModifyLetValue(t, runCode, 7)
		RunSetup(t)

		main()

		assert.Equal(t, []int{7}, exitCodes)
	})

	t.Run("the first signal cancels the stop context, the second the kill context and releases the signals", func(t *testing.T) {
		RunSetup(t)
		signals := make(chan os.Signal, 2)
		released := make(chan struct{})
		stop, kill := signalContexts(signals, func(got chan<- os.Signal) { assert.Equal(t, (chan<- os.Signal)(signals), got); close(released) })
		require.NoError(t, stop.Err())
		require.NoError(t, kill.Err())

		signals <- os.Interrupt
		require.Eventually(t, func() bool { return stop.Err() != nil }, 10*time.Second, time.Millisecond, "the first signal did not cancel the stop context")
		assert.NoError(t, kill.Err())

		signals <- os.Interrupt
		require.Eventually(t, func() bool { return kill.Err() != nil }, 10*time.Second, time.Millisecond, "the second signal did not cancel the kill context")
		select {
		case <-released:
		case <-time.After(10 * time.Second):
			t.Fatal("the signals were not released after the second one")
		}
	})
}
