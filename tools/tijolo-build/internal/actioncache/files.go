package actioncache

import (
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/instacart/go-merrors/merrors"
	"github.com/instacart/go-testhooks/testhooks"
)

// Hooks that let tests make the steps of writing a record fail.
var (
	syncErrHook   = testhooks.NewErrHook()
	renameErrHook = testhooks.NewErrHook()
)

// Files is an ActionCache made of plain files: the record of an action is the
// file records/<ab>/<hex>.json under the directory, with <hex> the action key and
// <ab> its first two characters. No index, no budget, nothing is removed.
//
// Writing is safe for several processes on Unix: the record goes to a file in
// tmp/, is synced and renamed into place, which replaces the old record
// atomically, so a reader sees the old record or the new one, never half of one.
// On Windows, which is not supported, a rename onto a file that is open can fail.
// The directory is not synced after the rename, so after a crash the old record
// may come back or a new one may be missing: that is a miss or an older result of
// the same action, never a wrong one. A Put that is killed leaves its file in
// tmp/, which nothing cleans up yet.
type Files struct {
	dir string
}

// NewFiles returns the action cache in dir, which is made when the first record is.
func NewFiles(dir string) *Files { return &Files{dir: dir} }

// path is where the record of a is.
func (f *Files) path(a ActionKey) string {
	h := hex.EncodeToString(a[:])
	return filepath.Join(f.dir, "records", h[:2], h+".json")
}

// Put implements ActionCache.
func (f *Files) Put(a ActionKey, r Result) (err error) {
	data, err := encode(r)
	if err != nil {
		return err
	}
	tmpDir := filepath.Join(f.dir, "tmp")
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return merrors.Wrap(err)
	}
	tmp, err := os.CreateTemp(tmpDir, "put-")
	if err != nil {
		return merrors.Wrap(err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // the temporary name is always removed; after a rename there is nothing to remove
	_, err = tmp.Write(data)
	if err == nil {
		err = syncErrHook.Apply(tmp.Sync())
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return merrors.Wrap(err, merrors.WithMessagef("cannot write the record of %s", a))
	}
	final := f.path(a)
	if err = os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
		return merrors.Wrap(err)
	}
	return merrors.Wrap(renameErrHook.Apply(os.Rename(tmp.Name(), final)))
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
