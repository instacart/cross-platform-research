// Package tmputil writes a file that has to appear all at once, and cleans up
// after the writers that were killed.
//
// A writer writes the bytes in a temporary file and then moves it to its name
// (Write). The writer holds a lock on the file from the moment it is made until
// it has been moved or given up, and the kernel releases the lock when the
// process ends, however it ends. So a file in the temporary directory that nobody
// holds a lock on belongs to a writer that is gone, or to one that has only just
// made it (Write makes the file again if it is removed before it is locked), and
// RemoveDead removes the first kind: no process ids to check, and no age to guess
// (a minimum age only keeps the cleaner away from a file that was just made and
// not locked yet).
//
// The lock is an flock on the open file, so it works between the processes of one
// machine (and the containers that share the directory and the kernel). The
// directory must be on a local file system that supports flock (network file
// systems such as NFS are not supported): Write fails, and says why, when locking
// is not supported, and so does RemoveDead when it has a file to lock (an empty
// directory tells nothing about it). On systems without flock (Windows), Write
// returns an error that says it is not supported yet, and so does RemoveDead
// when it has a file to lock.
package tmputil

import (
	"io"
	"os"

	"github.com/instacart/go-merrors/merrors"
	"github.com/instacart/go-testhooks/testhooks"
)

// Hooks that let tests make steps fail, or do what another process could do.
var (
	syncErrHook    = testhooks.NewErrHook()
	lockErrHook    = testhooks.NewErrHook()
	tryLockErrHook = testhooks.NewErrHook()
	// afterCreateHook is called with the name of a temporary file when it has
	// been made, before it is locked: the moment a cleaner could take it.
	afterCreateHook = testhooks.NewValueHook[func(name string)]()
)

// errCannotLock is the cause of a failure to lock a file: the system or the file
// system cannot, as opposed to a lock that somebody holds, which is not an error.
var errCannotLock = merrors.NewSentinel("a file could not be locked")

// attempts is how many times Write makes a file again when a cleaner removed the
// one it had just made, before it was locked.
const attempts = 3

// Write makes a file in dir, locked while it is written, and calls write with it,
// then syncs it and calls promote with its name: promote moves the file to where
// it belongs (a rename or a link). Whatever happens, the temporary name is gone
// and the lock is released when Write returns: when promote returns nil, the file
// is where it was moved to, and when anything fails, nothing is left.
func Write(dir string, write func(w io.Writer) error, promote func(name string) error) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return merrors.Wrap(err)
	}
	for range attempts {
		locked, err := writeOnce(dir, write, promote)
		if locked || err != nil {
			return err
		}
	}
	return merrors.Errorf("the temporary files in %s were taken by a cleaner as fast as they were made", dir)
}

// writeOnce tries one temporary file: create it, lock it, write, sync and
// promote. A cleaner may take the file between CreateTemp and tryLock (it sees
// a file nobody holds a lock on yet): then the lock is held by the cleaner, or
// the file no longer has its name. In that case writeOnce returns (false, nil)
// so Write can try another file; nothing waits for a lock. Once the file is
// locked, writeOnce returns locked=true so Write stops and returns the error.
func writeOnce(dir string, write func(w io.Writer) error, promote func(name string) error) (bool, error) {
	f, err := os.CreateTemp(dir, "put-")
	if err != nil {
		return false, merrors.Wrap(err)
	}
	locked := false
	// Remove the name only if it is still this file's (after a rename it is gone,
	// or another writer's). With the lock held, do it before closing, which
	// releases the lock: a cleaner cannot take the name meanwhile, so nobody else
	// can get it between the check and the removal. Without the lock the order
	// protects nothing, and an open file cannot be removed everywhere: close first.
	defer func() {
		named := stillNamed(f)
		if !locked {
			_ = f.Close()
		}
		if named {
			_ = os.Remove(f.Name())
		}
		_ = f.Close()
	}()
	if hook := afterCreateHook.Apply(nil); hook != nil {
		hook(f.Name())
	}
	locked, err = tryLock(f)
	if err = lockErrHook.Apply(err); err != nil {
		return false, merrors.Wrap(err)
	}
	if !locked || !stillNamed(f) {
		return false, nil
	}
	if err := write(f); err != nil {
		return true, merrors.Wrap(err)
	}
	if err := syncErrHook.Apply(f.Sync()); err != nil {
		return true, merrors.Wrap(err)
	}
	return true, merrors.Wrap(promote(f.Name()))
}

// stillNamed says whether the file still has its name in its directory.
func stillNamed(f *os.File) bool {
	byFD, errFD := f.Stat()
	byName, errName := os.Lstat(f.Name())
	return errFD == nil && errName == nil && os.SameFile(byFD, byName)
}
