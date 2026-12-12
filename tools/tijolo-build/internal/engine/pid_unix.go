//go:build unix

package engine

import (
	"errors"
	"syscall"
)

// pidAlive reports whether a process with this id exists. Signal 0 only checks
// that the process can be signalled: EPERM means it exists but belongs to
// someone else, which still counts as alive.
func pidAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
