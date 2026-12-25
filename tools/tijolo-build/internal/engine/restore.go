package engine

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/instacart/go-merrors/merrors"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/actioncache"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/store"
)

// lookup finds what the action a produced the last time it ran: the manifest of
// its outputs and the key of that manifest, when it is recorded and every file it
// names is still in the store. It reports false (a miss, not an error) for an
// action that has no record, and for one whose manifest or files have been removed
// from the store since. A cache that does not use the actions has no records.
func (c *cache) lookup(a actioncache.ActionKey) (manifest.Manifest, key.Key, bool, error) {
	if c.mode != useActions {
		return manifest.Manifest{}, key.Key{}, false, nil
	}
	res, err := c.actions.Get(a)
	if errors.Is(err, actioncache.ErrNotFound) {
		return manifest.Manifest{}, key.Key{}, false, nil
	}
	if err != nil {
		return manifest.Manifest{}, key.Key{}, false, merrors.Wrap(err)
	}
	m, err := c.readManifest(res.Outputs)
	if errors.Is(err, store.ErrNotFound) {
		return manifest.Manifest{}, key.Key{}, false, nil
	}
	if err != nil {
		return manifest.Manifest{}, key.Key{}, false, err
	}
	for _, k := range m.Entries {
		has, err := c.store.Has(k)
		if err != nil {
			return manifest.Manifest{}, key.Key{}, false, merrors.Wrap(err)
		}
		if !has {
			return manifest.Manifest{}, key.Key{}, false, nil
		}
	}
	return m, res.Outputs, true, nil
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

// restoreOutputs makes dir hold the files of the manifest with the key mk, at
// their paths, as copies (they are the outputs of a target, which the user may
// change) with the permissions a plain file or an executable has. dir must not
// exist, or be empty. A file, or the manifest, that is no longer in the store is an
// error that matches store.ErrNotFound.
//
// The manifest is read again here, after lookup read it, which costs a second read
// of one small blob per hit; if the manifest has gone from the store in between,
// the error matches store.ErrNotFound and the target runs again. After an error
// some of the files may be in dir, so the caller discards dir.
func (c *cache) restoreOutputs(ctx context.Context, dir string, mk key.Key) error {
	return merrors.Wrap(store.Materialize(ctx, c.store, mk, dir, store.Private))
}

// restoreTarget makes tj-out/<target> in projectDir hold the outputs with the
// manifest key mk, as it does after the target ran. declared says whether the
// target declares outputs: one that does not has no tj-out/<target>. The files are
// put together in a staging directory first (see withStaging), so the old outputs
// stay when a file cannot be restored; a file gone from the store gives an error
// that matches store.ErrNotFound.
func (c *cache) restoreTarget(ctx context.Context, stderr io.Writer, projectDir, target string, declared bool, mk key.Key) error {
	if !declared {
		return merrors.Wrap(os.RemoveAll(filepath.Join(projectDir, outDir, target)))
	}
	return withStaging(ctx, stderr, projectDir, target, func(staging string) error {
		return c.restoreOutputs(ctx, staging, mk)
	})
}
