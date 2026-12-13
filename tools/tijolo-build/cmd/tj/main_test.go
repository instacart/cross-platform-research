//go:build !notest

package main

import (
	"context"
	"os"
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
		assert.Equal(t, os.Environ(), gotOptions.Env)
		assert.Equal(t, os.TempDir(), gotOptions.TempDir)
		assert.Same(t, os.Stdout, gotOptions.Stdout)
		assert.Same(t, os.Stderr, gotOptions.Stderr)
		assert.Equal(t, []int{0}, exitCodes)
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
