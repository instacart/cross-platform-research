//go:build (linux || darwin || freebsd || netbsd || openbsd || dragonfly) && !notest

package tmputil

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWriteNamed(t *testing.T) {
	const poll = 5 * time.Millisecond
	ctx := context.Background()

	t.Run("the file has the name that was asked for while it is written, and is gone afterwards", func(t *testing.T) {
		dir := t.TempDir()
		var inWrite, inPromote string

		err := WriteNamed(ctx, dir, "app", poll, nil, func(w io.Writer) error {
			inWrite = w.(*os.File).Name()
			return nil
		}, func(name string) error {
			inPromote = name
			return nil
		})

		require.NoError(t, err)
		assert.Equal(t, filepath.Join(dir, "app"), inWrite)
		assert.Equal(t, filepath.Join(dir, "app"), inPromote)
		assert.Empty(t, names(t, dir))
	})

	t.Run("the directory is made when it is not there", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "a", "b")

		err := WriteNamed(ctx, dir, "app", poll, nil, writeString("x"), func(string) error { return nil })

		require.NoError(t, err)
		assert.DirExists(t, dir)
	})

	t.Run("writers of the same name run one after the other", func(t *testing.T) {
		dir := t.TempDir()
		inside, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		letGo := func() { once.Do(func() { close(release) }) }
		t.Cleanup(letGo) // however the test ends, the first writer is let go
		order := make(chan string, 4)
		first := make(chan error, 1)
		go func() {
			first <- WriteNamed(ctx, dir, "app", poll, nil, func(io.Writer) error {
				order <- "first in"
				close(inside)
				<-release
				order <- "first out"
				return nil
			}, func(string) error { return nil })
		}()
		<-inside
		second := make(chan error, 1)
		go func() {
			second <- WriteNamed(ctx, dir, "app", poll, nil, func(io.Writer) error {
				order <- "second in"
				return nil
			}, func(string) error { return nil })
		}()

		time.Sleep(10 * poll) // the second one has had the time to try, and must be waiting
		assert.Len(t, order, 1, "only the first one is in")
		letGo()

		require.NoError(t, <-first)
		require.NoError(t, <-second)
		assert.Equal(t, []string{"first in", "first out", "second in"}, []string{<-order, <-order, <-order})
		assert.Empty(t, names(t, dir))
	})

	t.Run("a writer that waits longer than it may gives up, and leaves the other one's file", func(t *testing.T) {
		dir := t.TempDir()
		holder, err := os.OpenFile(filepath.Join(dir, "app"), os.O_CREATE|os.O_RDWR, 0o644)
		require.NoError(t, err)
		defer holder.Close()
		locked, err := tryLock(holder)
		require.NoError(t, err)
		require.True(t, locked)
		called := false

		timeout, cancel := context.WithTimeout(ctx, 5*poll)
		defer cancel()

		waits := 0

		err = WriteNamed(timeout, dir, "app", poll, func() { waits++ }, func(io.Writer) error { called = true; return nil }, func(string) error { return nil })

		require.Error(t, err)
		assert.Equal(t, 1, waits, "waiting is called once, however many times it tries again")
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.ErrorContains(t, err, "gave up waiting for the lock on")
		assert.ErrorContains(t, err, filepath.Join(dir, "app"))
		assert.False(t, called)
		assert.Equal(t, []string{"app"}, names(t, dir))
	})

	t.Run("a file that a cleaner removed before it was locked is made again", func(t *testing.T) {
		dir := t.TempDir()
		calls := 0
		afterCreateHook.WithValue(func(name string) {
			calls++
			if calls == 1 {
				require.NoError(t, os.Remove(name))
			}
		}).SetupInTest(t)
		promoted := 0

		err := WriteNamed(ctx, dir, "app", poll, nil, writeString("x"), func(string) error { promoted++; return nil })

		require.NoError(t, err)
		assert.Equal(t, 2, calls)
		assert.Equal(t, 1, promoted)
		assert.Empty(t, names(t, dir))
	})

	t.Run("a directory that cannot be made, or a file that cannot be created, is an error", func(t *testing.T) {
		parent := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(parent, "file"), []byte("x"), 0o644))
		require.Error(t, WriteNamed(ctx, filepath.Join(parent, "file", "sub"), "app", poll, nil, writeString("x"), func(string) error { return nil }), "under a file")

		dir := filepath.Join(t.TempDir(), "tmp")
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.Chmod(dir, 0o555))
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		if f, err := os.Create(filepath.Join(dir, "probe")); err == nil { // a user that can write anyway (root)
			f.Close()
			t.Skip("this user can write to a read-only directory")
		}
		require.Error(t, WriteNamed(ctx, dir, "app", poll, nil, writeString("x"), func(string) error { return nil }), "a read-only directory")
	})

	t.Run("a name that is not a plain file name is an error, and nothing is made", func(t *testing.T) {
		dir := t.TempDir()
		for _, name := range []string{"", ".", "..", "a/b", "../x", "/abs"} {
			err := WriteNamed(ctx, dir, name, poll, nil, writeString("x"), func(string) error { return nil })

			require.Error(t, err, name)
			assert.ErrorContains(t, err, "is not a plain file name", name)
		}
		assert.Empty(t, names(t, dir))
	})

	t.Run("a lock that cannot be taken leaves the file, which may be another writer's", func(t *testing.T) {
		dir := t.TempDir()
		tryLockErrHook.WithError(syscall.ENOLCK).SetupInTest(t)

		err := WriteNamed(ctx, dir, "app", poll, nil, writeString("x"), func(string) error { return nil })

		require.Error(t, err)
		assert.ErrorIs(t, err, syscall.ENOLCK)
		assert.NotErrorIs(t, err, errUnsupported)
		assert.Equal(t, []string{"app"}, names(t, dir))
	})

	t.Run("a lock that is not supported on this system removes the file that was made", func(t *testing.T) {
		dir := t.TempDir()
		tryLockErrHook.WithError(syscall.EOPNOTSUPP).SetupInTest(t)

		err := WriteNamed(ctx, dir, "app", poll, nil, writeString("x"), func(string) error { return nil })

		require.Error(t, err)
		assert.ErrorIs(t, err, errUnsupported)
		assert.Empty(t, names(t, dir))
	})

	t.Run("write gets a file left by a writer that was killed as that writer left it", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "app"), []byte("left over"), 0o644))
		var got []byte

		err := WriteNamed(ctx, dir, "app", poll, nil, func(w io.Writer) error {
			var err error
			got, err = io.ReadAll(w.(*os.File))
			return err
		}, func(string) error { return nil })

		require.NoError(t, err)
		assert.Equal(t, "left over", string(got))
		assert.Empty(t, names(t, dir), "and the name is removed when the writer is done")
	})

	t.Run("a name that is a symlink, or a directory, is an error and not a wait, and is left alone", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "target")
		require.NoError(t, os.WriteFile(target, []byte("x"), 0o644))
		require.NoError(t, os.Symlink(target, filepath.Join(dir, "link")))
		require.NoError(t, os.Mkdir(filepath.Join(dir, "adir"), 0o755))

		for _, name := range []string{"link", "adir"} {
			err := WriteNamed(ctx, dir, name, poll, nil, writeString("y"), func(string) error { return nil })

			require.Error(t, err, name)
			assert.ErrorContains(t, err, "is not a regular file", name)
		}
		assert.Equal(t, []string{"adir", "link", "target"}, names(t, dir))
	})

	t.Run("a name that becomes a directory while the writer waits is an error, not a wait for ever", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "app")
		holder, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
		require.NoError(t, err)
		defer holder.Close()
		locked, err := tryLock(holder)
		require.NoError(t, err)
		require.True(t, locked)
		go func() {
			time.Sleep(3 * poll)
			// The holder is gone, and something that is not a regular file (a link to a
			// directory) took the name. It is renamed over the name, so that at no moment
			// is the name free for the writer to make its own file.
			link := filepath.Join(dir, "link")
			_ = os.Symlink(dir, link)
			_ = os.Rename(link, path)
		}()

		err = WriteNamed(ctx, dir, "app", poll, nil, writeString("x"), func(string) error { return nil })

		// Which message depends on whether the writer looks before or after the name
		// changes: the check of the name, or the open of a directory.
		require.Error(t, err)
		assert.Regexp(t, "is not a regular file|is a directory", err.Error())
	})

	t.Run("a polling interval that is not positive is an error", func(t *testing.T) {
		for _, d := range []time.Duration{0, -time.Second} {
			err := WriteNamed(ctx, t.TempDir(), "app", d, nil, writeString("x"), func(string) error { return nil })

			require.Error(t, err, d)
			assert.ErrorContains(t, err, "polling interval must be positive", d)
		}
		dir := filepath.Join(t.TempDir(), "never made")
		err := WriteNamed(ctx, dir, "app", 0, nil, writeString("x"), func(string) error { return nil })
		require.Error(t, err)
		assert.ErrorContains(t, err, "polling interval must be positive")
		assert.NoDirExists(t, dir)
	})
}
