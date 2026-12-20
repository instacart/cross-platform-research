package engine

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"

	"github.com/instacart/go-merrors/merrors"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/actioncache"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/store"
)

// lookup finds what the action a produced the last time it ran: the manifest of
// its outputs, when it is recorded and every file it names is still in the store.
// It reports false (a miss, not an error) for an action that has no record, and
// for one whose manifest or files have been removed from the store since. A nil
// cache has no records, and neither has one that does not use the actions.
func (c *cache) lookup(a actioncache.ActionKey) (manifest.Manifest, bool, error) {
	if c == nil || c.mode != useActions {
		return manifest.Manifest{}, false, nil
	}
	res, err := c.actions.Get(a)
	if errors.Is(err, actioncache.ErrNotFound) {
		return manifest.Manifest{}, false, nil
	}
	if err != nil {
		return manifest.Manifest{}, false, merrors.Wrap(err)
	}
	m, err := c.readManifest(res.Outputs)
	if errors.Is(err, store.ErrNotFound) {
		return manifest.Manifest{}, false, nil
	}
	if err != nil {
		return manifest.Manifest{}, false, err
	}
	for _, k := range m.Entries {
		has, err := c.store.Has(k)
		if err != nil {
			return manifest.Manifest{}, false, merrors.Wrap(err)
		}
		if !has {
			return manifest.Manifest{}, false, nil
		}
	}
	return m, true, nil
}

// readManifest reads the manifest with the key k from the store.
func (c *cache) readManifest(k key.Key) (manifest.Manifest, error) {
	r, err := c.store.Open(k)
	if err != nil {
		return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessagef("cannot open the manifest %s", k))
	}
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil {
		return manifest.Manifest{}, merrors.Wrap(err)
	}
	m, err := manifest.Decode(data)
	if err != nil {
		return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessagef("the manifest %s in the store", k))
	}
	return m, nil
}

// restoreOutputs writes the files of m from the store into dir, at their paths,
// with the permissions a plain file or an executable has. A file that is no longer
// in the store is an error that matches store.ErrNotFound.
//
// It stops at the first error and does not undo what it wrote: after an error
// some of the files may be in dir, so the caller discards dir. The cache must not
// be nil (a caller has one after a hit from lookup).
func (c *cache) restoreOutputs(ctx context.Context, dir string, m manifest.Manifest) error {
	paths := make([]string, 0, len(m.Entries))
	for path := range m.Entries {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return merrors.Wrap(err)
		}
		if err := c.restoreFile(filepath.Join(dir, filepath.FromSlash(path)), m.Entries[path]); err != nil {
			return merrors.Wrap(err, merrors.WithMessagef("cannot restore %s", path))
		}
	}
	return nil
}

// restoreFile writes the blob k to the file name, making the directories above it.
func (c *cache) restoreFile(name string, k key.Key) error {
	r, err := c.store.Open(k)
	if err != nil {
		return err
	}
	defer r.Close()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return merrors.Wrap(err)
	}
	perm := os.FileMode(0o644)
	if k.Mode.IsExecutable() {
		perm = 0o755
	}
	return merrors.Wrap(writeFile(name, r, perm))
}

// restoreTarget makes tj-out/<target> in projectDir hold the outputs m, as it
// does after the target ran. declared says whether the target declares outputs:
// one that does not has no tj-out/<target>. The files are put together in a
// staging directory first (see withStaging), so the old outputs stay when a file
// cannot be restored; a file gone from the store gives an error that matches
// store.ErrNotFound. The cache must not be nil.
func (c *cache) restoreTarget(ctx context.Context, stderr io.Writer, projectDir, target string, declared bool, m manifest.Manifest) error {
	if !declared {
		return merrors.Wrap(os.RemoveAll(filepath.Join(projectDir, outDir, target)))
	}
	return withStaging(ctx, stderr, projectDir, target, func(staging string) error {
		return c.restoreOutputs(ctx, staging, m)
	})
}
