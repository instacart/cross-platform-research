package store

import (
	"os"
	"path/filepath"

	"github.com/instacart/go-merrors/merrors"
	"github.com/instacart/go-testhooks/testhooks"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/fskey"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
)

// Hooks that let tests make a look at the file fail.
var (
	addFileStatErrHook  = testhooks.NewErrHook()
	addFileLstatErrHook = testhooks.NewErrHook()
)

// AddFile stores the file at path in s and returns its key: the one fskey makes
// for it (deterministic, with the sum of its bytes, as an executable when the
// owner can execute it). The file is read to make the key and, only when s does not
// have the blob yet, read again to put it, so a file that is there already costs a
// read and no write.
//
// A file that changes in between is an error that stores nothing: other bytes (Put
// checks them against the key), or a link that takes the place of the file. The
// mode of the key is the one the first read saw: an executable bit that changes in
// between is not looked for. A pipe that takes the place of the file in the moment
// between the two reads is not looked for either: opening it waits for a writer.
//
// path must be a regular file, not a link; a link on the way to it is followed.
func AddFile(s Store, path string) (key.Key, error) {
	path = filepath.Clean(path)
	fail := func(err error) (key.Key, error) {
		return key.Key{}, merrors.Wrap(err, merrors.WithMessagef("cannot add %s", path))
	}
	k, err := fskey.KeyFromFile(os.DirFS(filepath.Dir(path)), filepath.Base(path))
	if err != nil {
		return fail(err)
	}
	have, err := s.Has(k)
	if err != nil {
		return fail(err)
	}
	if have {
		return k, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return fail(err)
	}
	defer f.Close()
	opened, err := f.Stat()
	if err = addFileStatErrHook.Apply(err); err != nil {
		return fail(err)
	}
	named, err := os.Lstat(path)
	if err = addFileLstatErrHook.Apply(err); err != nil {
		return fail(err)
	}
	if !opened.Mode().IsRegular() || !os.SameFile(opened, named) {
		return fail(merrors.Errorf("the file changed after its key was made"))
	}
	if err := s.Put(k, f); err != nil {
		return fail(err)
	}
	return k, nil
}
