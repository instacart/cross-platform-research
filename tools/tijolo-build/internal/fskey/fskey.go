// Package fskey turns the files of a filesystem into keys: the key of a file,
// and the manifest (and so the key) of a set of files and directories.
//
// A file's key is the sha256 of its bytes, with the mode of an ordinary file or of
// an executable one: executable means the owner's execute bit is set, as in git.
// Nothing else about a file takes part (not its name, its times, its owner or its
// other permission bits), so the same bytes give the same key wherever they are,
// on systems that have an execute bit. Windows does not report one, so there every
// file would be a plain file and the same tree would get another key than on Unix:
// Windows is not supported yet.
//
// Every key is deterministic (domain d): these functions describe files that
// exist, and whether their content can be recomputed is up to whoever produced
// them (the target that made them), so a caller that needs n: keys will pass the
// domain in when there is one. Nothing needs it yet.
//
// Symlinks and special files (a pipe, a device) are errors, as they are where the
// worktree is built: symlinks are not supported yet. An empty directory has no
// entry: a manifest lists files.
package fskey

import (
	"crypto/sha256"
	"io"
	"io/fs"
	"strings"

	"github.com/instacart/go-merrors/merrors"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
)

// KeyFromFile is the key of the file name of fsys. The name is slash-separated and
// relative to the root of fsys (see fs.ValidPath). A directory, a symlink or a
// special file is an error. For a symlink on the way to name to be rejected, fsys
// must implement fs.ReadLinkFS (os.DirFS does): on another, fs.Lstat follows links.
func KeyFromFile(fsys fs.FS, name string) (key.Key, error) {
	info, err := lstatNoSymlinks(fsys, name)
	if err != nil {
		return key.Key{}, err
	}
	if !info.Mode().IsRegular() {
		return key.Key{}, merrors.Errorf("%s is not a regular file (a directory, or a special file)", name)
	}
	return hashFile(fsys, name)
}

// ManifestFromPaths is the manifest of the files at paths of fsys: each path is a file or a
// directory, and a directory brings all the files under it. The paths of the
// entries are the paths in fsys. A path listed inside another listed path adds
// nothing: the file is reached twice and has the same key both times. As for KeyFromFile, fsys
// must implement fs.ReadLinkFS for a symlink at a path to be rejected.
func ManifestFromPaths(fsys fs.FS, paths []string) (manifest.Manifest, error) {
	entries := map[string]key.Key{}
	for _, root := range paths {
		if _, err := lstatNoSymlinks(fsys, root); err != nil {
			return manifest.Manifest{}, err
		}
		err := fs.WalkDir(fsys, root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return merrors.Wrap(err)
			}
			if d.IsDir() {
				return nil
			}
			// The type comes from the entry, so that a special file is never opened
			// (opening a pipe would wait for the other end).
			if !d.Type().IsRegular() {
				return merrors.Errorf("%s is not a regular file or a directory (symlinks are not supported yet)", path)
			}
			k, err := hashFile(fsys, path)
			if err != nil {
				return err
			}
			entries[path] = k
			return nil
		})
		if err != nil {
			return manifest.Manifest{}, err
		}
	}
	return manifest.Manifest{Entries: entries}, nil
}

// hashFile streams the file name of fsys through sha256, so that a large file
// does not have to fit in memory, and makes its key. Whether it is executable is
// read from the open file, so that it is the file that was hashed.
func hashFile(fsys fs.FS, name string) (key.Key, error) {
	f, err := fsys.Open(name)
	if err != nil {
		return key.Key{}, merrors.Wrap(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return key.Key{}, merrors.Wrap(err)
	}
	if !info.Mode().IsRegular() { // it was something else when it was looked at
		return key.Key{}, merrors.Errorf("%s is not a regular file (it was something else when it was looked at)", name)
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return key.Key{}, merrors.Wrap(err, merrors.WithMessagef("reading %s", name))
	}
	k := key.Key{Domain: key.Det, Mode: key.File}
	if info.Mode().Perm()&0o100 != 0 {
		k.Mode = key.Exec
	}
	copy(k.Sum[:], h.Sum(nil))
	return k, nil
}

// lstatNoSymlinks returns the info of name, and checks that neither it nor a
// directory on the way to it is a symlink (fs.WalkDir would follow one at the
// root). The engine applies the same rule to the declared inputs, with the same
// words, in checkSource (worktree.go): keep the two in step, or let the engine use
// this one when it computes keys.
func lstatNoSymlinks(fsys fs.FS, name string) (fs.FileInfo, error) {
	var info fs.FileInfo
	parts := strings.Split(name, "/")
	for i := range parts {
		sub := strings.Join(parts[:i+1], "/")
		var err error
		info, err = fs.Lstat(fsys, sub)
		if err != nil {
			return nil, merrors.Wrap(err)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return nil, merrors.Errorf("%s is a symlink (symlinks are not supported yet)", sub)
		}
	}
	return info, nil
}
