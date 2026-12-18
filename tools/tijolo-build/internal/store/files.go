package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/instacart/go-merrors/merrors"
	"github.com/instacart/go-testhooks/testhooks"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
)

// Hooks that let tests make the steps of writing a blob fail.
var (
	syncErrHook  = testhooks.NewErrHook()
	chmodErrHook = testhooks.NewErrHook()
	linkErrHook  = testhooks.NewErrHook()
)

// Files is a Store made of plain files: no index, no budget, nothing is ever
// removed. A blob is the file blobs/<ab>/<hex>-<mode> under the directory, with
// <hex> the sha256 of the bytes, <ab> its first two characters and <mode> the
// mode of the key (100644, 100755 or 040000, as in the key). The same bytes as a
// plain and as an executable file are two blobs, so that either can be linked
// into a worktree with the right mode. The domain of the key is not in the name:
// the bytes do not depend on it. Blobs are read-only (0444, and 0555 for an
// executable).
//
// Writing is safe for several processes: the bytes go to a file in tmp/, are
// synced and then linked to their name, which does not replace a blob that is
// already there, so a reader never sees half a blob and two writers of the same
// blob both succeed (the bytes are the same). The directory is not synced after
// the link, so after a crash a blob may be missing even though Put returned: the
// store then says it is not there, which is a miss. A Put that is killed leaves its
// file in tmp/, which nothing cleans up yet.
type Files struct {
	dir string
}

// NewFiles returns the store in dir, which is made when the first blob is.
func NewFiles(dir string) *Files { return &Files{dir: dir} }

// path is where the blob of k is.
func (f *Files) path(k key.Key) string {
	sum := hex.EncodeToString(k.Sum[:])
	return filepath.Join(f.dir, "blobs", sum[:2], sum+"-"+k.Mode.String())
}

// perm is the permission bits of the file of a blob.
func perm(m key.Mode) fs.FileMode {
	if m.IsExecutable() {
		return 0o555
	}
	return 0o444
}

// Put implements Store.
func (f *Files) Put(k key.Key, r io.Reader) (err error) {
	if !k.Valid() {
		return merrors.Errorf("cannot store under the invalid key %s", k)
	}
	final := f.path(k)
	tmpDir := filepath.Join(f.dir, "tmp")
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return merrors.Wrap(err)
	}
	tmp, err := os.CreateTemp(tmpDir, "put-")
	if err != nil {
		return merrors.Wrap(err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // the temporary name is always removed; after a link the blob keeps the file
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(tmp, h), r)
	if err == nil {
		err = merrors.Wrap(syncErrHook.Apply(tmp.Sync()))
	}
	if closeErr := tmp.Close(); err == nil {
		err = merrors.Wrap(closeErr)
	}
	if err != nil {
		return merrors.Wrap(err, merrors.WithMessagef("cannot write %s", k))
	}
	if [sha256.Size]byte(h.Sum(nil)) != k.Sum {
		return merrors.Errorf("the bytes do not have the sum of %s", k)
	}
	if err = chmodErrHook.Apply(os.Chmod(tmp.Name(), perm(k.Mode))); err != nil {
		return merrors.Wrap(err)
	}
	if err = os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
		return merrors.Wrap(err)
	}
	// A link, not a rename: it publishes the file without ever replacing one that is
	// already there, which may be linked into worktrees (the temporary name is
	// removed on the way out either way).
	if err = linkErrHook.Apply(os.Link(tmp.Name(), final)); err != nil && !errors.Is(err, fs.ErrExist) {
		return merrors.Wrap(err)
	}
	return nil
}

// Open implements Store.
func (f *Files) Open(k key.Key) (io.ReadCloser, error) {
	file, err := os.Open(f.path(k))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, merrors.Wrap(ErrNotFound, merrors.WithMessagef("%s", k))
	}
	if err != nil {
		return nil, merrors.Wrap(err)
	}
	return file, nil
}

// Has implements Store.
func (f *Files) Has(k key.Key) (bool, error) {
	_, err := os.Lstat(f.path(k))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, merrors.Wrap(err)
}
