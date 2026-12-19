package actioncache

import (
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/instacart/go-merrors/merrors"
	"github.com/instacart/go-testhooks/testhooks"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/tmputil"
)

// Hooks that let tests make the steps of writing a record fail.
var (
	renameErrHook = testhooks.NewErrHook()
)

// Files is an ActionCache made of plain files: the record of an action is the
// file records/<ab>/<hex>.json under the directory, with <hex> the action key and
// <ab> its first two characters. No index, no budget, nothing is removed.
//
// Writing is safe for several processes on Unix: the record goes to a locked
// file in tmp/ (see tmputil), is synced and renamed into place, which replaces
// the old record atomically, so a reader sees the old record or the new one,
// never half of one. Put needs a file system that can lock files, and fails
// where there is none (Windows, which is not supported yet). The directory is
// not synced after the rename, so after a crash the old record may come back or a
// new one may be missing: that is a miss or an older result of the same action,
// never a wrong one. A Put that is killed leaves its file in TmpDir, with no lock
// on it any more.
type Files struct {
	dir string
}

// NewFiles returns the action cache in dir, which is made when the first record is.
func NewFiles(dir string) *Files { return &Files{dir: dir} }

// TmpDir is the directory where records are written before they are renamed into
// place; what a killed writer leaves is there.
func (f *Files) TmpDir() string { return filepath.Join(f.dir, "tmp") }

// path is where the record of a is.
func (f *Files) path(a ActionKey) string {
	h := hex.EncodeToString(a[:])
	return filepath.Join(f.dir, "records", h[:2], h+".json")
}

// Put implements ActionCache.
func (f *Files) Put(a ActionKey, r Result) error {
	data, err := encode(r)
	if err != nil {
		return err
	}
	final := f.path(a)
	write := func(w io.Writer) error {
		_, err := w.Write(data)
		return merrors.Wrap(err)
	}
	promote := func(tmp string) error {
		if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
			return merrors.Wrap(err)
		}
		return merrors.Wrap(renameErrHook.Apply(os.Rename(tmp, final)))
	}
	return merrors.Wrap(tmputil.Write(f.TmpDir(), write, promote), merrors.WithMessagef("cannot write the record of %s", a))
}

// Get implements ActionCache.
func (f *Files) Get(a ActionKey) (Result, error) {
	data, err := os.ReadFile(f.path(a))
	if errors.Is(err, fs.ErrNotExist) {
		return Result{}, merrors.Wrap(ErrNotFound, merrors.WithMessagef("%s", a))
	}
	if err != nil {
		return Result{}, merrors.Wrap(err)
	}
	r, err := decode(data)
	if err != nil {
		return Result{}, merrors.Wrap(err, merrors.WithMessagef("the record of %s", a))
	}
	return r, nil
}
