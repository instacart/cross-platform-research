package engine

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/instacart/go-merrors/merrors"
	"github.com/instacart/go-testhooks/testhooks"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/actioncache"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/store"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/tmputil"
)

var removeDeadErrHook = testhooks.NewErrHook()

// tmpMinAge is how old a file in the tmp directory of the store or of the action
// cache must be to be looked at as a leftover. The lock tells a leftover from a
// file being written; the age keeps the cleaner away from a file that was just
// made and not locked yet.
const tmpMinAge = time.Minute

// cache is what the engine keeps between runs: the content of the outputs of the
// targets that ran.
type cache struct {
	store store.Store
	// actions remembers what each action produced, by the key of the action.
	actions actioncache.ActionCache
	// noActions says that the actions are not used: lookup finds nothing and record
	// remembers nothing, so every target runs. The store is still used.
	noActions bool
}

// openCache opens the cache in dir (Options.CacheDir), and removes the leftovers
// of writers that were killed, in the store and in the action cache (said on
// stderr when that fails: it is not a reason to stop). An empty dir means no
// cache, and it returns nil. With noActions the cache does not use the actions
// (see cache.noActions).
func openCache(dir string, noActions bool, stderr io.Writer, now time.Time) *cache {
	if dir == "" {
		return nil
	}
	files := store.NewFiles(filepath.Join(dir, "store"))
	actions := actioncache.NewFiles(filepath.Join(dir, "actions"))
	for _, tmp := range []string{files.TmpDir(), actions.TmpDir()} {
		_, err := tmputil.RemoveDead(tmp, now, tmpMinAge, nil)
		if err = removeDeadErrHook.Apply(err); err != nil {
			fmt.Fprintf(stderr, "tj: cannot clean up %s: %v\n", tmp, err)
		}
	}
	return &cache{store: files, actions: actions, noActions: noActions}
}

// keepOutputs puts the outputs of a target in the store: the files, which are in
// dir at the paths of m, and the manifest m. A nil cache keeps nothing.
func (c *cache) keepOutputs(dir string, m manifest.Manifest) error {
	if c == nil {
		return nil
	}
	paths := make([]string, 0, len(m.Entries))
	for path := range m.Entries {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		if err := c.keepFile(filepath.Join(dir, filepath.FromSlash(path)), m, path); err != nil {
			return err
		}
	}
	k, err := m.Key()
	var data []byte
	if err == nil {
		data, err = m.Encode()
	}
	if err != nil {
		return merrors.Wrap(err)
	}
	return merrors.Wrap(c.store.Put(k, bytes.NewReader(data)), merrors.WithMessage("cannot keep the manifest of its outputs"))
}

// keepFile puts one file of the outputs in the store.
func (c *cache) keepFile(file string, m manifest.Manifest, path string) error {
	f, err := os.Open(file)
	if err != nil {
		return merrors.Wrap(err)
	}
	defer f.Close()
	return merrors.Wrap(c.store.Put(m.Entries[path], f), merrors.WithMessagef("cannot keep %s", path))
}

// record remembers that the action a produced the outputs m. The outputs must be
// in the store already (see keepOutputs), so that a record never names what is
// not there. A nil cache records nothing, and neither does one that does not use
// the actions.
func (c *cache) record(a actioncache.ActionKey, m manifest.Manifest) error {
	if c == nil || c.noActions {
		return nil
	}
	k, err := m.Key()
	if err != nil {
		return merrors.Wrap(err)
	}
	return merrors.Wrap(c.actions.Put(a, actioncache.Result{Outputs: k}))
}
