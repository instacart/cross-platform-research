package store

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/instacart/go-merrors/merrors"
)

// modeBits are the bits of a mode that os.Chmod sets: the permissions, and setuid,
// setgid and sticky, which a mode built from Perm() alone would lose.
const modeBits = fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky

// RemoveAll removes the file or the tree at path, as os.RemoveAll does, and also a
// tree with read-only directories, which os.RemoveAll cannot remove as a user that
// is not root (a directory without write permission keeps its entries from being
// removed). A path that is not there is not an error.
func RemoveAll(path string) error {
	err := os.RemoveAll(path)
	if err == nil || !errors.Is(err, fs.ErrPermission) {
		return merrors.Wrap(err)
	}
	// A directory that is read-only: make the ones that the owner cannot write to
	// writable, and remove again. Only a permission error gets here, so that a
	// failure of another kind (a mount point, an I/O error) leaves the modes of the
	// tree as they were. A directory that cannot be changed or read fails the
	// second removal, with its error.
	allowOwnerWrite(path)
	return merrors.Wrap(os.RemoveAll(path))
}

// allowOwnerWrite gives the owner write permission to the directories under root
// (and root) that lack it, and changes nothing else: not the files, which removing
// does not need, and not the directories that the owner can already write to, so
// that a directory that is private stays so. The other bits of a directory stay,
// setgid and sticky among them.
func allowOwnerWrite(root string) {
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil && info.Mode().Perm()&0o200 == 0 {
			_ = os.Chmod(p, info.Mode()&modeBits|0o200)
		}
		return nil
	})
}
