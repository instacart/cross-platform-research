package engine

import (
	"fmt"
	"io"
	"path/filepath"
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

// actionMode says what a cache does with the actions it remembers.
type actionMode int

const (
	// useActions looks an action up before its target runs, and records it after.
	useActions actionMode = iota
	// skipActions neither looks actions up nor records them, so every target
	// runs. The store is still used (tj build --no-cache).
	skipActions
	// checkActions does not look actions up and does not record them either:
	// every target runs, and the outputs are compared with what the action
	// produced the last time (tj build --check-determinism, see check).
	checkActions
)

// cache is what the engine keeps between runs: the content of the outputs of the
// targets that ran.
type cache struct {
	store store.Store
	// actions remembers what each action produced, by the key of the action.
	actions actioncache.ActionCache
	// mode says what is done with the actions (see actionMode).
	mode actionMode
	// downloads is the directory where the downloads of the fetch targets are
	// made.
	downloads string
}

// newCache is the cache that keeps the blobs in s and the actions in a, and does
// with the actions what mode says.
func newCache(s store.Store, a actioncache.ActionCache, mode actionMode) *cache {
	return &cache{store: s, actions: a, mode: mode}
}

// cacheOf is the cache the options ask for: the one made of o.Store, o.Actions and
// o.DownloadsDir when they are given, or else the one in o.CacheDir (see
// openCache). Giving neither, giving both ways, or giving only some of o.Store,
// o.Actions and o.DownloadsDir, is an error: a cache is required.
func cacheOf(o Options, mode actionMode, now time.Time) (*cache, error) {
	given := 0
	for _, has := range []bool{o.Store != nil, o.Actions != nil, o.DownloadsDir != ""} {
		if has {
			given++
		}
	}
	if given != 0 && given != 3 {
		return nil, merrors.Errorf("Options.Store, Options.Actions and Options.DownloadsDir go together: give all three or none")
	}
	if given == 3 {
		if o.CacheDir != "" {
			return nil, merrors.Errorf("Options.CacheDir cannot be given with Options.Store, Options.Actions and Options.DownloadsDir")
		}
		c := newCache(o.Store, o.Actions, mode)
		c.downloads = o.DownloadsDir
		return c, nil
	}
	if o.CacheDir == "" {
		return nil, merrors.Errorf("a cache is required: give Options.CacheDir, or Options.Store, Options.Actions and Options.DownloadsDir")
	}
	return openCache(o.CacheDir, mode, o.Stderr, now), nil
}

// openCache opens the cache in dir (Options.CacheDir), and removes the leftovers
// of writers that were killed, in the store and in the action cache (said on
// stderr when that fails: it is not a reason to stop). The cache does with the
// actions what mode says.
func openCache(dir string, mode actionMode, stderr io.Writer, now time.Time) *cache {
	files := store.NewFiles(filepath.Join(dir, "store"))
	actions := actioncache.NewFiles(filepath.Join(dir, "actions"))
	for _, tmp := range []string{files.TmpDir(), actions.TmpDir()} {
		_, err := tmputil.RemoveDead(tmp, now, tmpMinAge, nil)
		if err = removeDeadErrHook.Apply(err); err != nil {
			fmt.Fprintf(stderr, "tj: cannot clean up %s: %v\n", tmp, err)
		}
	}
	c := newCache(files, actions, mode)
	c.downloads = filepath.Join(dir, "downloads")
	return c
}

// record remembers that the action a produced the outputs m. The outputs must be
// in the store already (see extractOutputs), so that a record never names what is
// not there. A cache that does not use the actions (any mode but useActions)
// records nothing.
func (c *cache) record(a actioncache.ActionKey, m manifest.Manifest) error {
	if c.mode != useActions {
		return nil
	}
	k, err := m.Key()
	if err != nil {
		return merrors.Wrap(err)
	}
	return merrors.Wrap(c.actions.Put(a, actioncache.Result{Outputs: k}))
}
