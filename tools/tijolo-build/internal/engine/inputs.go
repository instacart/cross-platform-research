package engine

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/instacart/go-merrors/merrors"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/store"
)

// addInputs puts the files that the command of a target will see in the store, and
// returns their manifest and the key of it, which is in the store too. Each input
// is a path of the project, or ":name" for the outputs of another target, which are
// in tj-out/<name> and come in at their own relative paths. Each file goes in with
// store.AddFile, which makes its key (so nothing here hashes) and writes it only
// when the store does not have it.
//
// An input that does not exist, or that has a symlink or a special file in it, is
// an error, and so is a path that two inputs give, even when they would give the
// same file. A directory brings the files under it, and one with no files in it
// brings nothing. The manifest has a key (its Key is checked here, so a name that a
// manifest cannot hold fails the target).
func addInputs(s store.Store, projectDir string, inputs []string) (manifest.Manifest, key.Key, error) {
	entries := map[string]key.Key{}
	// add puts the files of the path rel of the directory root in the store.
	add := func(root, rel string) error {
		return fs.WalkDir(os.DirFS(root), rel, func(path string, d fs.DirEntry, err error) error {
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
			if _, ok := entries[path]; ok {
				return merrors.Errorf("%s is given twice: two of the declared paths provide it", path)
			}
			k, err := store.AddFile(s, filepath.Join(root, filepath.FromSlash(path)))
			if err != nil {
				return err
			}
			entries[path] = k
			return nil
		})
	}
	for _, in := range inputs {
		if name, ok := strings.CutPrefix(in, ":"); ok {
			dir := filepath.Join(projectDir, outDir, name)
			if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
				return manifest.Manifest{}, key.Key{}, merrors.Wrap(
					merrors.Errorf("the outputs of target %s are not in %s: it did not run before", name, filepath.Join(outDir, name)),
					merrors.WithMessagef("input %s", in))
			}
			if err := add(dir, "."); err != nil {
				return manifest.Manifest{}, key.Key{}, merrors.Wrap(err, merrors.WithMessagef("input %s", in))
			}
			continue
		}
		if err := checkSource(projectDir, in); errors.Is(err, fs.ErrNotExist) {
			return manifest.Manifest{}, key.Key{}, merrors.Errorf("input %s does not exist in the project", in)
		} else if err != nil {
			return manifest.Manifest{}, key.Key{}, merrors.Wrap(err, merrors.WithMessagef("input %s", in))
		}
		if err := add(projectDir, in); err != nil {
			return manifest.Manifest{}, key.Key{}, merrors.Wrap(err, merrors.WithMessagef("input %s", in))
		}
	}
	m := manifest.Manifest{Entries: entries}
	k, err := m.Key()
	var data []byte
	if err == nil {
		data, err = m.Encode()
	}
	if err != nil {
		return manifest.Manifest{}, key.Key{}, merrors.Wrap(err, merrors.WithMessage("cannot make the key of its inputs"))
	}
	if err := s.Put(k, bytes.NewReader(data)); err != nil {
		return manifest.Manifest{}, key.Key{}, merrors.Wrap(err, merrors.WithMessage("cannot keep the manifest of its inputs"))
	}
	return m, k, nil
}
