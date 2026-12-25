package store

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/instacart/go-merrors/merrors"
	"github.com/instacart/go-testhooks/testhooks"
)

// sealChmodErrHook lets a test make the change of a directory to read-only fail.
var sealChmodErrHook = testhooks.NewErrHook()

// Seal makes the directories of the tree at dir read-only, dir itself included: it
// takes the write permission away from them (from the owner, the group and the
// others) and keeps their other bits, setgid and sticky among them. A tool that
// runs in the tree, or someone who looks into it, then cannot add, remove or rename
// a file in it by accident.
//
// It changes only directories: a file is left as it is (the files of a Shared
// fileset are read-only already, and a Private one is the copy of its owner), and
// so is a link, which is not followed. A directory that has no write permission
// already is not touched. dir that is a file, or a link, is not an error and
// changes nothing; one that is not there is an error that matches fs.ErrNotExist.
//
// It is not a security boundary: the user that owns the directories can change
// their modes back, and root writes anywhere. A tree that is sealed cannot be
// removed by os.RemoveAll as a user that is not root: use RemoveAll. A sealed dir
// cannot be renamed into another directory either (that changes dir itself, which
// needs write permission), so seal a directory inside what is moved: make the tree
// in tmp/x/sealed, seal tmp/x/sealed, and rename tmp/x.
//
// The context is checked before each entry: a cancelled one stops the walk, with
// an error that matches its own. When Seal fails, or is cancelled, some of the
// directories may be sealed and some not.
func Seal(ctx context.Context, dir string) error {
	return merrors.Wrap(filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err != nil || !d.IsDir() {
			return err
		}
		// WalkDir calls this before it reads the directory, and reading does not need
		// the write permission, so the walk goes on into the directory after the chmod.
		info, err := d.Info()
		if err == nil && info.Mode().Perm()&0o222 != 0 {
			if err = sealChmodErrHook.Apply(nil); err == nil {
				err = os.Chmod(p, info.Mode()&modeBits&^0o222)
			}
		}
		return merrors.Wrap(err, merrors.WithMessagef("cannot seal %s", p))
	}))
}
