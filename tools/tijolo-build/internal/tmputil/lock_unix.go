//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package tmputil

import (
	"errors"
	"os"
	"syscall"

	"github.com/instacart/go-merrors/merrors"
)

// tryLock takes an exclusive lock on f, which lasts until f is closed, if nobody
// holds one, and says whether it did. That somebody holds one is not an error;
// anything else is (for example a file system that cannot lock, which also matches
// errUnsupported). It does not wait,
// so it is not interrupted by a signal.
func tryLock(f *os.File) (bool, error) {
	err := tryLockErrHook.Apply(syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, syscall.EWOULDBLOCK):
		return false, nil
	default:
		cause := err
		if errors.Is(err, syscall.EOPNOTSUPP) || errors.Is(err, syscall.ENOSYS) {
			cause = errors.Join(errUnsupported, err)
		}
		return false, merrors.Wrap(cause, merrors.WithMessagef("cannot lock %s (the file system must support flock)", f.Name()))
	}
}
