//go:build !unix

package engine

import "os"

// fileOwner says nothing on systems without Unix file owners: the checks of the
// owner and of the mode of the directory of the runs are both skipped there, where
// directory modes do not mean what they mean on Unix (Windows reports 0777). The
// commands of tj still need /bin/sh, so builds do not run on those systems yet.
func fileOwner(os.FileInfo) (uid int, ok bool) { return 0, false }
