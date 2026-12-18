package engine

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/instacart/go-merrors/merrors"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/fskey"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
)

// printOutputsKey prints the key of the outputs of the target, which has just
// run: the key of the fileset of the files in tj-out/<target>, with their paths
// relative to it. A target without outputs has the key of the empty fileset.
func printOutputsKey(o Options, target string) error {
	dir := filepath.Join(o.Dir, outDir, target)
	m := manifest.Manifest{}
	// Only a directory that is not there means no outputs: a file that goes missing
	// during the walk is an error, not an empty fileset.
	if _, err := os.Lstat(dir); err == nil {
		if m, err = fskey.ManifestFromPaths(os.DirFS(dir), []string{"."}); err != nil {
			return merrors.Wrap(err, merrors.WithMessagef("target %s: cannot read its outputs", target))
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return merrors.Wrap(err, merrors.WithMessagef("target %s: cannot read its outputs", target))
	}
	k, err := m.Key()
	if err != nil {
		return merrors.Wrap(err, merrors.WithMessagef("target %s: cannot make the key of its outputs", target))
	}
	fmt.Fprintln(o.Stdout, k)
	return nil
}
