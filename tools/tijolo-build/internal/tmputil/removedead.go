package tmputil

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/instacart/go-merrors/merrors"
	"github.com/instacart/go-testhooks/testhooks"
)

// Hooks that let tests make steps of RemoveDead fail, or do what another process could do.
var (
	statErrHook = testhooks.NewErrHook()
	// beforeCleanHook is called with the name of a file RemoveDead is about to
	// look at: the moment its writer could finish.
	beforeCleanHook = testhooks.NewValueHook[func(name string)]()
	// afterTryLockHook is called with the name of a file RemoveDead has locked,
	// before it removes it: the moment its name could be another file's.
	afterTryLockHook = testhooks.NewValueHook[func(name string)]()
)

// RemoveDead removes the files in dir that no writer holds a lock on and that
// were last changed at least minAge before now, and returns how many. They are
// the leftovers of writers that were killed. The age is not what tells a
// leftover from a live file (the lock does that); it keeps the cleaner away from
// a file that was just made, which its writer has not had time to lock.
//
// For each file it removes, cleanup (when it is not nil) is called with its name
// first, with the lock held, to remove what the writer left next to it. When it
// fails the file stays and the error is reported.
//
// A directory that is not there has nothing to remove. What is not a regular
// file is left alone. A file that cannot be examined or removed does not stop
// the others: the errors are joined, except that a system that cannot lock files
// is said once, not for every file. A file that is gone by then (its writer
// finished) is not an error, and is not counted.
func RemoveDead(dir string, now time.Time, minAge time.Duration, cleanup func(name string) error) (int, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, merrors.Wrap(err)
	}
	removed := 0
	var errs []error
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		dead, err := removeIfUnlocked(filepath.Join(dir, e.Name()), now.Add(-minAge), cleanup)
		if dead {
			removed++
		}
		if err != nil {
			errs = append(errs, err)
			if errors.Is(err, errUnsupported) {
				break // the same for every file: it is said once
			}
		}
	}
	return removed, errors.Join(errs...)
}

// removeIfUnlocked removes the file if it was last changed before cutoff, nobody
// holds a lock on it and the name still points to it, and says whether it did.
// The lock is held while it is removed, so a writer that tries to lock the file
// at that moment sees it held and makes another one.
func removeIfUnlocked(name string, cutoff time.Time, cleanup func(name string) error) (bool, error) {
	if hook := beforeCleanHook.Apply(nil); hook != nil {
		hook(name)
	}
	f, err := os.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, merrors.Wrap(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err = statErrHook.Apply(err); err != nil {
		return false, merrors.Wrap(err)
	}
	if !info.ModTime().Before(cutoff) {
		return false, nil // made a moment ago: its writer may not have locked it yet
	}
	locked, err := tryLock(f)
	if err != nil || !locked {
		return false, err // a writer is working on it, or the lock failed
	}
	if hook := afterTryLockHook.Apply(nil); hook != nil {
		hook(name)
	}
	if !stillNamed(f) {
		return false, nil // its writer finished, and the name is another file now
	}
	// What the writer left besides the file goes first: if this fails or the
	// process dies, the file stays and the next cleaner tries again.
	if cleanup != nil {
		if err := cleanup(name); err != nil {
			return false, merrors.Wrap(err, merrors.WithMessagef("cannot clean up after %s", name))
		}
	}
	if err := os.Remove(name); err != nil {
		return false, merrors.Wrap(err)
	}
	return true, nil
}
