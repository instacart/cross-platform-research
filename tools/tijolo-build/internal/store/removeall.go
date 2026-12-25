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
// tree with directories that the owner cannot use, which os.RemoveAll cannot remove
// as a user that is not root: a directory without write permission keeps its
// entries from being removed, and one without read or search permission cannot be
// entered. A path that is not there is not an error.
func RemoveAll(path string) error {
	err := os.RemoveAll(path)
	if err == nil || !errors.Is(err, fs.ErrPermission) {
		return merrors.Wrap(err)
	}
	// A directory that the owner cannot use: give the owner what it lacks, and
	// remove again. Only a permission error gets here, so that a failure of another
	// kind (a mount point, an I/O error) leaves the modes of the tree as they were.
	// A directory that cannot be changed fails the second removal, with its error.
	allowOwnerAccess(path)
	return merrors.Wrap(os.RemoveAll(path))
}

// allowOwnerAccess gives the owner read, write and search permission on the
// directories under root (and root) that lack any of them, which removing the tree
// needs, and changes nothing else: not the files, which removing does not need, and
// not the directories that the owner can already use. The other bits of a directory
// stay, setgid and sticky among them. The walk changes a directory before it reads
// it, so one that could not be read is entered.
func allowOwnerAccess(root string) {
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil && info.Mode().Perm()&0o700 != 0o700 {
			_ = os.Chmod(p, info.Mode()&modeBits|0o700)
		}
		return nil
	})
}
