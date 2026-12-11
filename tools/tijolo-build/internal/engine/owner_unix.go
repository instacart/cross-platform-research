//go:build unix

package engine

import (
	"os"
	"syscall"
)

// fileOwner returns the user id that owns the file, and false when the system
// does not say.
func fileOwner(info os.FileInfo) (uid int, ok bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Uid), true
}
