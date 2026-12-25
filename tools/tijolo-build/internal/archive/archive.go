// Package archive reads the files out of an archive into the store.
package archive

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"github.com/instacart/go-merrors/merrors"
	"github.com/instacart/go-testhooks/testhooks"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/store"
)

// openFileHook lets a test replace os.OpenFile, which makes the file that holds an
// entry, for example by one that fails.
var openFileHook = testhooks.NewValueHook[func(name string, flag int, perm os.FileMode) (*os.File, error)]()

// ExtractTarGz reads the gzip-compressed tar stream r and puts each regular file
// of it in the store s, and returns the manifest of the files: the path of each
// one, relative to the root of the archive, and its key. The key is the one that
// store.AddFile makes: the sum of the bytes, and an executable when the owner of
// the file can execute it (the 0100 bit of the mode of the entry).
//
// Directories and the global headers of pax are skipped: a directory exists
// because of the files in it, and a directory with no file in it is not kept (a
// manifest has files only). A symlink, a hard link, a device, a pipe and any
// other entry is an error, as are a path that is not relative and clean (an
// absolute path, a .. component), a path that appears twice and a path that is
// both a file and a directory.
//
// The context is checked before each entry: a cancelled one stops the reading with
// an error that matches its own, and what was put in the store stays there.
//
// Each file is written to a directory made in tmpDir while it is read (the key
// needs the whole file first), and the directory is removed at the end. Nothing
// limits the size of what is read: the archive is trusted to be of a size the disk
// can hold, as its digest is checked by the caller.
func ExtractTarGz(ctx context.Context, r io.Reader, s store.Store, tmpDir string) (manifest.Manifest, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessage("the archive is not gzip"))
	}
	spool, err := os.MkdirTemp(tmpDir, "extract-")
	if err != nil {
		return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessage("cannot make a directory to read the archive in"))
	}
	defer os.RemoveAll(spool)

	entries := map[string]key.Key{}
	tr := tar.NewReader(gz)
	for n := 0; ; n++ {
		if err := ctx.Err(); err != nil {
			return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessage("the archive was not read to the end"))
		}
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessage("cannot read the archive"))
		}
		switch hdr.Typeflag {
		case tar.TypeDir, tar.TypeXGlobalHeader:
			continue
		case tar.TypeReg:
		default:
			return manifest.Manifest{}, merrors.Errorf("entry %q is not a regular file or a directory (type %q): symlinks and special files are not supported", hdr.Name, hdr.Typeflag)
		}
		name := path.Clean(hdr.Name)
		if name == "." || !fs.ValidPath(name) {
			return manifest.Manifest{}, merrors.Errorf("entry %q has a path that is not relative and clean", hdr.Name)
		}
		if _, ok := entries[name]; ok {
			return manifest.Manifest{}, merrors.Errorf("entry %q is in the archive twice", name)
		}
		k, err := add(s, spool, fmt.Sprint(n), tr, hdr.Mode&0o100 != 0)
		if err != nil {
			return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessagef("entry %q", name))
		}
		entries[name] = k
	}
	m := manifest.Manifest{Entries: entries}
	if _, err := m.Key(); err != nil {
		return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessage("the files of the archive do not make a manifest"))
	}
	return m, nil
}

// add writes the bytes of r to a file called name in dir, with the mode the key
// needs, and puts the file in the store.
func add(s store.Store, dir, name string, r io.Reader, executable bool) (key.Key, error) {
	mode := os.FileMode(0o600)
	if executable {
		mode = 0o700
	}
	file := filepath.Join(dir, name)
	f, err := openFileHook.Apply(os.OpenFile)(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return key.Key{}, merrors.Wrap(err)
	}
	_, err = io.Copy(f, r)
	if closed := f.Close(); err == nil {
		err = closed
	}
	if err != nil {
		return key.Key{}, merrors.Wrap(err, merrors.WithMessage("cannot read its bytes"))
	}
	defer os.Remove(file)
	return store.AddFile(s, file)
}
