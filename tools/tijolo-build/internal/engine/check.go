package engine

import (
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/instacart/go-merrors/merrors"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/actioncache"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/store"
)

// check compares the outputs m that a target just made with the outputs the
// cache remembers for the same action a, when the cache is in checkActions mode
// (any other cache, and a nil one, checks nothing). The same action is the same
// command, environment and inputs, so outputs that differ mean that the target
// is not deterministic, or that something it reads is not in the action. It says
// on stderr what it found, and fails for outputs that differ, naming the files
// when the earlier manifest is still in the store. It never records anything:
// the record that is compared is the one an earlier build made.
func (c *cache) check(stderr io.Writer, target string, a actioncache.ActionKey, m manifest.Manifest) error {
	if c == nil || c.mode != checkActions {
		return nil
	}
	k, err := m.Key()
	if err != nil {
		return merrors.Wrap(err, merrors.WithMessagef("target %s: cannot make the key of its outputs", target))
	}
	res, err := c.actions.Get(a)
	if errors.Is(err, actioncache.ErrNotFound) {
		fmt.Fprintf(stderr, "tj: target %s: no earlier record of this action: nothing to compare\n", target)
		return nil
	}
	if err != nil {
		return merrors.Wrap(err, merrors.WithMessagef("target %s: cannot read the record of its action", target))
	}
	if res.Outputs == k {
		fmt.Fprintf(stderr, "tj: target %s: same outputs as the last time this action ran\n", target)
		return nil
	}
	detail := ""
	switch earlier, err := c.readManifest(res.Outputs); {
	case err == nil:
		detail = "\n  " + strings.Join(differences(earlier, m), "\n  ")
	case errors.Is(err, store.ErrNotFound):
		detail = " (the earlier outputs are no longer in the store, so the files that differ are not known)"
	default:
		return merrors.Wrap(err, merrors.WithMessagef("target %s: cannot read the earlier outputs of its action", target))
	}
	return merrors.Errorf("target %s is not deterministic: the same action made the outputs %s and now %s%s", target, res.Outputs, k, detail)
}

// differences lists, one line each and ordered by path, the files that are not
// the same in the earlier outputs and the new ones.
func differences(earlier, now manifest.Manifest) []string {
	var lines []string
	for path, k := range now.Entries {
		old, ok := earlier.Entries[path]
		switch {
		case !ok:
			lines = append(lines, path+": only in the new outputs")
		case old != k:
			lines = append(lines, path+": the content or the mode changed")
		}
	}
	for path := range earlier.Entries {
		if _, ok := now.Entries[path]; !ok {
			lines = append(lines, path+": only in the earlier outputs")
		}
	}
	sort.Strings(lines)
	return lines
}
