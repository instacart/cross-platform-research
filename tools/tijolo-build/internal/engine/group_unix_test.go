//go:build unix && !notest

package engine

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	. "github.com/instacart/go-testsetup/testsetup"
)

func TestKillGroupOnCancel(t *testing.T) {
	dir := Let(t, func(t *testing.T) string { return t.TempDir() })
	tempDir := Let(t, func(t *testing.T) string { return t.TempDir() })
	pidFile := Let(t, func(t *testing.T) string { return filepath.Join(t.TempDir(), "pid") })
	var stdout, stderr bytes.Buffer
	AddSetup(t, func(t *testing.T) {
		stdout.Reset()
		stderr.Reset()
	})

	// runUntilCancelled runs a command that writes the pid of a process it
	// started to the pid file, cancels the run once the file exists and returns
	// that pid and how long the run took after the cancel.
	runUntilCancelled := func(t *testing.T, command string, kill context.Context, afterCancel func(cancel func())) (pid int, took time.Duration) {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		errs := make(chan error, 1)
		go func() {
			errs <- inRunDir(ctx, Options{Dir: dir(), TempDir: tempDir(), Env: map[string]string{"PATH": "/usr/bin:/bin"}, Stdout: &stdout, Stderr: &stderr, Kill: kill},
				Target{Name: "t", Kind: "exec", Spec: &execSpec{Command: strings.ReplaceAll(command, "PIDFILE", pidFile())}})
		}()
		require.Eventually(t, func() bool {
			data, err := os.ReadFile(pidFile())
			if err != nil || !strings.HasSuffix(string(data), "\n") {
				return false
			}
			pid, err = strconv.Atoi(strings.TrimSpace(string(data)))
			return err == nil
		}, 10*time.Second, 10*time.Millisecond)
		start := time.Now()
		afterCancel(cancel)
		select {
		case err := <-errs:
			require.Error(t, err)
		case <-time.After(20 * time.Second):
			t.Fatal("the run did not end after it was cancelled")
		}
		return pid, time.Since(start)
	}
	dead := func(t *testing.T, pid int) {
		t.Helper()
		assert.Eventually(t, func() bool { return !pidAlive(pid) }, 10*time.Second, 10*time.Millisecond, "process %d is still alive", pid)
	}

	t.Run("cancelling stops a process the shell started, not only the shell", func(t *testing.T) {
		RunSetup(t)

		pid, _ := runUntilCancelled(t, "sleep 60 & echo $! > PIDFILE; wait", nil, func(cancel func()) { cancel() })

		dead(t, pid)
	})

	t.Run("a command that ignores the request to stop is killed after the grace period", func(t *testing.T) {
		RunSetup(t)
		graceHook.WithValue(100 * time.Millisecond).SetupInTest(t)

		pid, _ := runUntilCancelled(t, "trap '' TERM; echo $$ > PIDFILE; while :; do sleep 1; done", nil, func(cancel func()) { cancel() })

		dead(t, pid)
	})

	t.Run("the kill context kills a command that ignores the request to stop at once", func(t *testing.T) {
		RunSetup(t)
		graceHook.WithValue(time.Hour).SetupInTest(t)
		kill, killNow := context.WithCancel(context.Background())
		defer killNow()

		pid, took := runUntilCancelled(t, "trap '' TERM; echo $$ > PIDFILE; while :; do sleep 1; done", kill, func(cancel func()) {
			cancel()
			killNow()
		})

		dead(t, pid)
		assert.Less(t, took, 10*time.Second)
	})

	t.Run("a background process that ignores the request to stop is killed even when the shell exits first", func(t *testing.T) {
		RunSetup(t)
		graceHook.WithValue(200 * time.Millisecond).SetupInTest(t)

		pid, _ := runUntilCancelled(t, `sh -c 'trap "" TERM; echo $$ > PIDFILE; sleep 600' >/dev/null 2>&1 & wait`, nil, func(cancel func()) { cancel() })

		dead(t, pid)
	})
}
