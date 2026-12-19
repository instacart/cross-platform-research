//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package tmputil

import (
	"os"

	"github.com/instacart/go-merrors/merrors"
)

// errUnsupported is what tryLock returns where files cannot be locked.
var errUnsupported = merrors.New("temporary files are not supported on this system yet (they need file locks)")

func tryLock(*os.File) (bool, error) { return false, errUnsupported }
