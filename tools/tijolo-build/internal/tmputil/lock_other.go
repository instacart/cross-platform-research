//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package tmputil

import (
	"os"

	"github.com/instacart/go-merrors/merrors"
)

// tryLock fails where files cannot be locked.
func tryLock(*os.File) (bool, error) {
	return false, merrors.Wrap(errUnsupported, merrors.WithMessage("temporary files are not supported on this system yet (they need file locks)"))
}
