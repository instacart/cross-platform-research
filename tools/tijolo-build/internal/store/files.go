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
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/tmputil"
)

// Hooks that let tests make the steps of writing a blob fail.
var (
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
// Writing is safe for several processes on Unix: the bytes go to a locked file
// in tmp/ (see tmputil), are synced and then linked to their name, which does not
// replace a blob that is already there. So a reader never sees half a blob, and
// two writers of the same blob both succeed (the bytes are the same). The
// directory is not synced after the link, so after a crash a blob may be missing
// even though Put or Add returned: the store then says it is not there, which is a
// miss. A Put or an Add that is killed leaves its file in TmpDir, with no lock on
// it any more. Writing needs a file system that can lock files, and fails where
// there is none (Windows, which is not supported yet).
type Files struct {
	dir string
}

// NewFiles returns the store in dir, which is made when the first blob is.
func NewFiles(dir string) *Files { return &Files{dir: dir} }

// TmpDir is the directory where blobs are written before they are linked to
// their names; what a killed writer leaves is there.
func (f *Files) TmpDir() string { return filepath.Join(f.dir, "tmp") }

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
func (f *Files) Put(k key.Key, r io.Reader) error {
	if !k.Valid() {
		return merrors.Errorf("cannot store under the invalid key %s", k)
	}
	_, err := f.write(r, k.Mode, &k)
	return merrors.Wrap(err, merrors.WithMessagef("cannot store %s", k))
}

// Add implements Store: the key is made from the bytes as they are written, in the
// domain d, so the bytes are read once and nothing can change between the key and
// what is stored.
func (f *Files) Add(r io.Reader, mode key.Mode) (key.Key, error) {
	if !mode.Valid() {
		return key.Key{}, merrors.Errorf("cannot store bytes with the invalid mode %s", mode)
	}
	k, err := f.write(r, mode, nil)
	return k, merrors.Wrap(err, merrors.WithMessage("cannot add the bytes"))
}

// write stores the bytes of r as a blob of the mode and returns its key. When want
// is not nil the bytes must have its sum, and the key is want; otherwise the key
// is made from the bytes.
func (f *Files) write(r io.Reader, mode key.Mode, want *key.Key) (key.Key, error) {
	var k key.Key
	h := sha256.New()
	write := func(w io.Writer) error {
		if _, err := io.Copy(io.MultiWriter(w, h), r); err != nil {
			return merrors.Wrap(err)
		}
		sum := [sha256.Size]byte(h.Sum(nil))
		if want != nil && sum != want.Sum {
			return merrors.Errorf("the bytes do not have the sum of %s", *want)
		}
		k = key.Key{Domain: key.Det, Mode: mode, Sum: sum}
		if want != nil {
			k = *want
		}
		return nil
	}
	// A link, not a rename: it publishes the file without ever replacing one that is
	// already there, which may be linked into worktrees (Write removes the temporary
	// name afterwards).
	promote := func(tmp string) error {
		final := f.path(k)
		if err := chmodErrHook.Apply(os.Chmod(tmp, perm(mode))); err != nil {
			return merrors.Wrap(err)
		}
		if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
			return merrors.Wrap(err)
		}
		if err := linkErrHook.Apply(os.Link(tmp, final)); err != nil && !errors.Is(err, fs.ErrExist) {
			return merrors.Wrap(err)
		}
		return nil
	}
	if err := tmputil.Write(f.TmpDir(), write, promote); err != nil {
		return key.Key{}, err
	}
	return k, nil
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

// LocalPath implements Local: the blob is a file.
func (f *Files) LocalPath(k key.Key) (string, error) {
	if _, err := os.Lstat(f.path(k)); errors.Is(err, fs.ErrNotExist) {
		return "", merrors.Wrap(ErrNotFound, merrors.WithMessagef("%s", k))
	} else if err != nil {
		return "", merrors.Wrap(err)
	}
	return f.path(k), nil
}

// Has implements Store.
func (f *Files) Has(k key.Key) (bool, error) {
	_, err := os.Lstat(f.path(k))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, merrors.Wrap(err)
}
