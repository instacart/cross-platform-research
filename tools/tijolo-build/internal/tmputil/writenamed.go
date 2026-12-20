package tmputil

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/instacart/go-merrors/merrors"
)

// WriteNamed is Write with a file that has a fixed name in dir. The writers of
// the same name are serialized: one that finds the file locked waits for it,
// and calls waiting, when it is not nil, once, the first time that happens,
// trying again every poll until ctx is done, and then fails with an error that
// wraps the error of ctx (so errors.Is(err, context.DeadlineExceeded) says that
// it ran out of time). The wait is a poll and not a blocking lock, which a
// signal cannot interrupt. A file left by a writer that was killed is reused (the
// lock tells that nobody holds it), as that writer left it: write gets it with
// whatever it holds, and truncates it if it needs to. A writer can also remove
// what that one left next to it, knowing nobody else is using it. name must be
// a plain file name, and what is at that name, if there is anything, a regular
// file (a symlink is an error). The name is removed when the writer is done; if
// the lock cannot be taken it stays, unless the system has no file locks at all.
func WriteNamed(ctx context.Context, dir, name string, poll time.Duration, waiting func(), write func(w io.Writer) error, promote func(name string) error) error {
	if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
		return merrors.Errorf("%q is not a plain file name", name)
	}
	if poll <= 0 {
		return merrors.Errorf("the polling interval must be positive, not %v", poll)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return merrors.Wrap(err)
	}
	path := filepath.Join(dir, name)
	waited := false
	for {
		// Looked at every time: something else could take the name while we wait.
		if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
			return merrors.Errorf("%s is not a regular file", path)
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			return merrors.Wrap(err)
		}
		locked, err := useFile(f, write, promote)
		if locked || err != nil {
			return err
		}
		if !waited && waiting != nil {
			waiting() // once, the first time the lock is not free
		}
		waited = true
		select {
		case <-ctx.Done():
			return merrors.Wrap(ctx.Err(), merrors.WithMessagef("gave up waiting for the lock on %s", path))
		case <-time.After(poll):
		}
	}
}
