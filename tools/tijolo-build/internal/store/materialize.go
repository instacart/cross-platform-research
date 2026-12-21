package store

import (
	"errors"
	"io"
	"io/fs"
	"os"

	"github.com/instacart/go-merrors/merrors"
	"github.com/instacart/go-testhooks/testhooks"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
)

// ErrNoLocalPath is what LocalPath reports for a store that keeps its blobs
// somewhere that is not a file on this machine.
var ErrNoLocalPath = merrors.NewSentinel("the store has no file for it on this machine")

// Local is a Store whose blobs are files on this machine, so that a blob can be
// linked instead of copied. A store that can sometimes do it and sometimes not
// (a fake over a store with no files) says so with ErrNoLocalPath.
type Local interface {
	// LocalPath is the path of the file that holds the blob of k, which must
	// not be written to. It is an error that matches ErrNotFound for a blob that
	// is not in the store, and one that matches ErrNoLocalPath for a store that
	// has no file for it.
	LocalPath(k key.Key) (string, error)
}

// materializeLinkErrHook lets a test make the link of Materialize fail.
var materializeLinkErrHook = testhooks.NewErrHook()

// Materialize makes the file dst with the bytes of k, which must be in s, with
// the permissions of the blob (0444, or 0555 for an executable). dst must not
// exist: when it does, the error matches fs.ErrExist and nothing is changed. A
// blob that is not in s gives an error that matches ErrNotFound. Only the keys of
// a file (key.File and key.Exec) can be materialized: a fileset is a manifest, a
// list of files, and is an error.
//
// The file is a hard link to the blob when s has files (see Local) and dst is on
// the same file system, so that nothing is copied, and the link keeps the blob's
// data alive even if the store later removes its name for it. Where that does not
// work (another file system, one with no hard links, a store with no files) the
// bytes are copied. A hard link shares the data with the blob, so a program that
// writes to dst would change the blob: the permissions are read-only, which does
// not stop the user that owns the files from changing them.
func Materialize(s Store, k key.Key, dst string) error {
	if k.Mode != key.File && k.Mode != key.Exec {
		return merrors.Errorf("cannot materialize %s: it is not the key of a file", k)
	}
	if l, ok := s.(Local); ok {
		src, err := l.LocalPath(k)
		switch {
		case err == nil:
			// The hook fails the link before it is made, as a file system that cannot link does.
			if err = materializeLinkErrHook.Apply(nil); err == nil {
				err = os.Link(src, dst)
			}
			if err == nil {
				return nil
			}
			if errors.Is(err, fs.ErrExist) {
				return merrors.Wrap(err)
			}
			if errors.Is(err, fs.ErrNotExist) {
				// The blob went away since LocalPath, or dst's directory is missing: look
				// again, so that the first gives ErrNotFound and the second its own error.
				if _, lerr := os.Lstat(src); lerr != nil {
					return merrors.Wrap(ErrNotFound, merrors.WithMessagef("%s", k))
				}
				return merrors.Wrap(err)
			}
			// Any other failure of the link (another file system, no hard links here,
			// a link that is not allowed) is answered by a copy. When the problem is not
			// about linking (no permission in dst's directory, say), the copy fails the
			// same way and its error is the one returned.
		case errors.Is(err, ErrNoLocalPath):
		default:
			return err
		}
	}
	return copyBlob(s, k, dst)
}

// copyBlob writes dst with the bytes of k.
func copyBlob(s Store, k key.Key, dst string) (err error) {
	in, err := s.Open(k)
	if err != nil {
		return err
	}
	defer in.Close()
	// O_EXCL: dst must not be there, and the file is never opened through a link.
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return merrors.Wrap(err)
	}
	defer func() {
		if err != nil {
			_ = os.Remove(dst)
		}
	}()
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return merrors.Wrap(err, merrors.WithMessagef("cannot copy %s", k))
	}
	return merrors.Wrap(os.Chmod(dst, perm(k.Mode)))
}
