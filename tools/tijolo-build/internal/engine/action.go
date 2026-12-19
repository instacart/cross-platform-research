package engine

import (
	"io/fs"
	"os"

	"github.com/instacart/go-merrors/merrors"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/actioncache"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/actionkey"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/fskey"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
)

// actionKeyOf is the key of the action of an exec target that is about to run in
// worktree: what the command is, what it is expected to produce, the environment
// it sees, and the files that are in the worktree.
func actionKeyOf(worktree string, t Target, spec *execSpec, env []string) (actioncache.ActionKey, error) {
	inputs, err := worktreeKey(worktree)
	if err != nil {
		return actioncache.ActionKey{}, err
	}
	return actionkey.Action{Kind: t.Kind, Command: spec.Command, Outputs: spec.Outputs, Env: env, Inputs: inputs}.Key(), nil
}

// worktreeKey is the key of the fileset of the files in dir. It is enough to look
// at the files: a fileset has files only, and copyTree never makes a directory
// with no files in it, so the worktree has none for the key to miss.
func worktreeKey(dir string) (key.Key, error) {
	fsys := os.DirFS(dir)
	var paths []string
	err := fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			paths = append(paths, path)
		}
		return err
	})
	if err != nil {
		return key.Key{}, merrors.Wrap(err, merrors.WithMessagef("cannot list the files in %s", dir))
	}
	m, err := fskey.ManifestFromPaths(fsys, paths)
	if err != nil {
		return key.Key{}, err
	}
	k, err := m.Key()
	return k, merrors.Wrap(err)
}
