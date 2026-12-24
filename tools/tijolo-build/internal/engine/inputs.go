package engine

import (
	"bytes"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/instacart/go-merrors/merrors"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/store"
)

// addInputs puts the files that the command of a target will see in the store, and
// returns their manifest and the key of it, which is in the store too. Each input
// is a path of the project, or ":name" for the outputs of another target: those are
// the manifest that the engine kept when that target ran (or was answered by the
// cache) in this run (the map made), and come in at their own relative paths. Their files
// are in the store already, and tj-out is not read. Each file of the project goes
// in with store.AddFile, which makes its key (so nothing here hashes) and writes it
// only when the store does not have it.
//
// An input that does not exist, or that has a symlink or a special file in it, is
// an error, and so is a path that two inputs give by their targets (":name"), or
// by a target and a path of the project, even when they would give the same file.
// A file that two paths of the project reach (a directory and a file in it) is
// in once. A directory brings the files under it, and one with no files in it
// brings nothing. The manifest has a key (its Key is checked here, so a name that a
// manifest cannot hold fails the target).
func addInputs(s store.Store, projectDir string, inputs []string, made map[string]manifest.Manifest) (manifest.Manifest, key.Key, error) {
	return collect(s, projectDir, "input", inputs, made, nil)
}

// collect is addInputs that leaves out what skip says to skip: a file or a
// directory (with all that is in it) of the project. skip is given the path
// relative to the project, with slashes; it can be the path of an input itself
// (skipping a listed directory brings nothing, and is not an error). It is not
// asked about the outputs of the targets that ":name" inputs take. noun is what
// an entry of inputs is called in a message ("input", "output", "include entry").
func collect(s store.Store, projectDir, noun string, inputs []string, made map[string]manifest.Manifest, skip func(path string) bool) (manifest.Manifest, key.Key, error) {
	entries := map[string]key.Key{}
	// from is the input that provides each path.
	from := map[string]string{}
	// claim fails when a path was given already by another input, and names both.
	claim := func(path, in string) error {
		if first, ok := from[path]; ok {
			return merrors.Errorf("%s is given twice: by %s %s and by %s %s", path, noun, first, noun, in)
		}
		from[path] = in
		return nil
	}
	// add puts the files of the path rel of the directory root in the store.
	add := func(root, rel string) error {
		return fs.WalkDir(os.DirFS(root), rel, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return merrors.Wrap(err)
			}
			if skip != nil && skip(path) {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			// The type comes from the entry, so that a special file is never opened
			// (opening a pipe would wait for the other end).
			if !d.Type().IsRegular() {
				return merrors.Errorf("%s is not a regular file or a directory (symlinks are not supported yet)", path)
			}
			if first, ok := from[path]; ok {
				if _, dep := dependency(first); !dep {
					// The same file of the project, reached by two paths.
					return nil
				}
			}
			if err := claim(path, rel); err != nil {
				return err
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
		if name, ok := dependency(in); ok {
			outs, ok := made[name]
			if !ok {
				return manifest.Manifest{}, key.Key{}, merrors.Wrap(
					merrors.Errorf("the outputs of target %s are not known: it did not run before", name),
					merrors.WithMessagef("%s %s", noun, in))
			}
			for _, path := range slices.Sorted(maps.Keys(outs.Entries)) {
				if err := claim(path, in); err != nil {
					return manifest.Manifest{}, key.Key{}, merrors.Wrap(err, merrors.WithMessagef("%s %s", noun, in))
				}
				entries[path] = outs.Entries[path]
			}
			continue
		}
		if err := checkSource(projectDir, in); errors.Is(err, fs.ErrNotExist) {
			return manifest.Manifest{}, key.Key{}, merrors.Errorf("%s %s does not exist in the project", noun, in)
		} else if err != nil {
			return manifest.Manifest{}, key.Key{}, merrors.Wrap(err, merrors.WithMessagef("%s %s", noun, in))
		}
		if err := add(projectDir, in); err != nil {
			return manifest.Manifest{}, key.Key{}, merrors.Wrap(err, merrors.WithMessagef("%s %s", noun, in))
		}
	}
	m := manifest.Manifest{Entries: entries}
	k, err := m.Key()
	var data []byte
	if err == nil {
		data, err = m.Encode()
	}
	if err != nil {
		return manifest.Manifest{}, key.Key{}, merrors.Wrap(err, merrors.WithMessage("cannot make the key of the manifest"))
	}
	if err := s.Put(k, bytes.NewReader(data)); err != nil {
		return manifest.Manifest{}, key.Key{}, merrors.Wrap(err, merrors.WithMessage("cannot keep the manifest"))
	}
	return m, k, nil
}
