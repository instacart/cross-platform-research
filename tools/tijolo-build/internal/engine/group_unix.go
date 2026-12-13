//go:build unix

package engine

import (
	"context"
	"os/exec"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/instacart/go-testhooks/testhooks"
)

// graceHook lets a test shorten how long a cancelled command has to finish
// after it was asked to stop, before it is killed.
var graceHook = testhooks.NewValueHook[time.Duration]()

// groupPoll is how often a cancelled run looks for the processes of the group
// that are still alive.
const groupPoll = 10 * time.Millisecond

// killGroupOnCancel makes cmd run in a process group of its own and makes
// cancelling the command's context stop the whole group, not only the shell:
// first with SIGTERM, then with SIGKILL when the grace period is over, or at
// once when kill is done (a second request to stop). The returned function
// must be called when cmd.Run has returned: after a cancel it waits until no
// process of the group is left, killing the stragglers when the grace period
// is over, so nothing outlives the run even when the shell exits first.
func killGroupOnCancel(cmd *exec.Cmd, kill context.Context) (finished func()) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	grace := graceHook.Apply(5 * time.Second)
	done := make(chan struct{})
	var cancelled atomic.Bool
	var deadline time.Time // written before cancelled is set, read after
	cmd.Cancel = func() error {
		pgid := cmd.Process.Pid // the group leader is the shell
		deadline = time.Now().Add(grace)
		cancelled.Store(true)
		// A shell that ignores SIGTERM keeps cmd.Run from returning, so the
		// kill cannot wait for it.
		go func() {
			timer := time.NewTimer(grace)
			defer timer.Stop()
			select {
			case <-done:
			case <-timer.C:
				_ = syscall.Kill(-pgid, syscall.SIGKILL)
			case <-kill.Done():
				_ = syscall.Kill(-pgid, syscall.SIGKILL)
			}
		}()
		// The group can only be gone already (ESRCH), which is what we want.
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
		return nil
	}
	return func() {
		close(done)
		if !cancelled.Load() {
			return
		}
		pgid := cmd.Process.Pid
		// EPERM (a process of another user in the group) also ends the wait; such
		// a process cannot be killed either.
		for time.Now().Before(deadline) && kill.Err() == nil && syscall.Kill(-pgid, 0) == nil {
			time.Sleep(groupPoll)
		}
		_ = syscall.Kill(-pgid, syscall.SIGKILL) // ESRCH when the group is already gone
	}
}
