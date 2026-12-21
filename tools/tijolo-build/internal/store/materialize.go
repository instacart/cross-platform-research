package store

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/instacart/go-merrors/merrors"
	"github.com/instacart/go-testhooks/testhooks"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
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

// Sharing says what the caller may do with a file that Materialize makes.
type Sharing int

const (
	// Shared is a file that must not be written to: it is read-only (0444, or 0555
	// for an executable) and may share its data with the blob, as a hard link does.
	// It is the zero value, so the safe choice is the one a caller gets by default.
	Shared Sharing = iota
	// Private is the caller's own copy, which may be changed: its permissions let
	// the owner write (0644, or 0755 for an executable), and a change never reaches
	// the blob. A command that edits its inputs in place, such as go mod tidy,
	// needs its inputs this way.
	Private
)

// perm is the permission bits of a file of mode m that is shared this way.
func (sh Sharing) perm(m key.Mode) fs.FileMode {
	if sh == Private {
		if m.IsExecutable() {
			return 0o755
		}
		return 0o644
	}
	return perm(m)
}

// Materialize makes dst hold what k names, as sharing says. k must be in s, and is
// the key of either:
//
//   - a file (key.File or key.Exec): dst is the file, with the bytes of k. dst must
//     not exist.
//   - a fileset (key.Fileset): dst is a directory with the files of the manifest at
//     their paths, each made as a file is, in directories made as they need. dst
//     must not exist, or be an empty directory (the one a caller has just made to
//     fill).
//
// A dst that is there, other than the empty directory that a fileset accepts, gives
// an error that matches fs.ErrExist, and nothing is changed. A blob, or a manifest,
// that is not in s gives an error that matches ErrNotFound. The context is checked
// before each file: a cancelled one is an error that matches its own.
//
// A failed file is not left: its dst is removed. A failed fileset is not undone:
// some of its files may be in dst, and the caller discards dst (it is the one that
// knows how, as with the staging directory of an output).
//
// A Shared file is a hard link to the blob when s has files (see Local) and dst is
// on the same file system, so that nothing is copied, and the link keeps the
// blob's data alive even if the store later removes its name for it. Where that
// does not work (another file system, one with no hard links, a store with no
// files) the bytes are copied, and the file is read-only all the same, so that
// what a caller may do does not depend on the file system. A hard link shares the
// data with the blob, so a program that writes to it would change the blob: the
// permissions do not stop the user that owns the files from changing them. A
// Private file is always a copy.
//
// The directories of a fileset are made as os.MkdirAll makes them, 0755 less the
// umask, and so is dst when Materialize makes it; an empty dst that the caller
// made is left as it is.
func Materialize(ctx context.Context, s Store, k key.Key, dst string, sharing Sharing) error {
	if sharing != Shared && sharing != Private {
		return merrors.Errorf("cannot materialize %s: unknown sharing %d", k, sharing)
	}
	if err := ctx.Err(); err != nil {
		return merrors.Wrap(err)
	}
	switch k.Mode {
	case key.File, key.Exec:
		return materializeFile(s, k, dst, sharing)
	case key.Fileset:
		return materializeTree(ctx, s, k, dst, sharing)
	}
	return merrors.Errorf("cannot materialize %s: it is not the key of a file or a fileset", k)
}

// materializeTree makes the directory dst with the files of the manifest k.
func materializeTree(ctx context.Context, s Store, k key.Key, dst string, sharing Sharing) error {
	// The manifest, and what is wrong with it, before anything is made.
	m, err := readManifest(s, k)
	if err != nil {
		return err
	}
	paths := slices.Sorted(maps.Keys(m.Entries))
	for _, path := range paths {
		if ek := m.Entries[path]; ek.Mode != key.File && ek.Mode != key.Exec {
			return merrors.Errorf("cannot materialize %s: %s is not the key of a file", path, ek)
		}
	}
	if err := makeDir(dst); err != nil {
		return err
	}
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return merrors.Wrap(err)
		}
		name := filepath.Join(dst, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			return merrors.Wrap(err)
		}
		if err := materializeFile(s, m.Entries[path], name, sharing); err != nil {
			return merrors.Wrap(err, merrors.WithMessagef("cannot materialize %s", path))
		}
	}
	return nil
}

// materializeFile makes the file dst with the bytes of k, which is the key of a file.
func materializeFile(s Store, k key.Key, dst string, sharing Sharing) error {
	if l, ok := s.(Local); ok && sharing == Shared {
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
	return copyBlob(s, k, dst, sharing.perm(k.Mode))
}

// copyBlob writes dst with the bytes of k and the permissions mode.
func copyBlob(s Store, k key.Key, dst string, mode fs.FileMode) (err error) {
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
	return merrors.Wrap(os.Chmod(dst, mode))
}

// readManifest reads the manifest with the key k from the store.
func readManifest(s Store, k key.Key) (manifest.Manifest, error) {
	r, err := s.Open(k)
	if err != nil {
		return manifest.Manifest{}, err
	}
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil {
		return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessagef("cannot read the manifest %s", k))
	}
	m, err := manifest.Decode(data)
	if err != nil {
		return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessagef("the manifest %s in the store", k))
	}
	return m, nil
}

// makeDir makes the directory dst, or accepts one that is there and empty.
func makeDir(dst string) error {
	err := os.Mkdir(dst, 0o755)
	if err == nil {
		return nil
	}
	if !errors.Is(err, fs.ErrExist) {
		return merrors.Wrap(err)
	}
	// Lstat, not Stat: a link to an empty directory is not an empty directory, and
	// what is made must be in dst itself.
	if info, lerr := os.Lstat(dst); lerr != nil || !info.IsDir() {
		return merrors.Wrap(err)
	}
	if entries, rerr := os.ReadDir(dst); rerr != nil || len(entries) > 0 {
		return merrors.Wrap(err) // a directory with something in it
	}
	return nil
}
