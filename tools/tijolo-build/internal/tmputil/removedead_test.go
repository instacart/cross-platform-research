//go:build (linux || darwin || freebsd || netbsd || openbsd || dragonfly) && !notest

package tmputil

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRemoveDead(t *testing.T) {
	later := time.Now().Add(time.Hour) // "now" for the files made in the test: they are old enough
	// file makes a file nobody has locked: the leftover of a writer that was killed.
	file := func(t *testing.T, dir, name string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte("x"), 0o644))
		return path
	}

	t.Run("files nobody holds a lock on are removed, and a file with a live writer is kept", func(t *testing.T) {
		dir := t.TempDir()
		file(t, dir, "dead-1")
		file(t, dir, "dead-2")
		final := filepath.Join(t.TempDir(), "final") // made here: the writer must not use t
		writing, release := make(chan struct{}), make(chan struct{})
		var releaseOnce sync.Once
		stop := func() { releaseOnce.Do(func() { close(release) }) }
		t.Cleanup(stop) // however the test ends, the writer is let go
		done := make(chan error, 1)
		go func() {
			done <- Write(dir, func(w io.Writer) error {
				_, err := io.WriteString(w, "partial")
				close(writing)
				<-release // the writer is alive here, holding its lock
				return err
			}, func(tmp string) error { return os.Rename(tmp, final) })
		}()
		<-writing

		removed, err := RemoveDead(dir, later, time.Minute)

		require.NoError(t, err)
		assert.Equal(t, 2, removed)
		live := names(t, dir)
		require.Len(t, live, 1, "the file of the live writer")
		assert.True(t, strings.HasPrefix(live[0], "put-"))

		stop()
		require.NoError(t, <-done)
		assert.Empty(t, names(t, dir))
	})

	t.Run("a writer that was killed leaves a file that is removed", func(t *testing.T) {
		dir := t.TempDir()
		// What a killed writer leaves: a file that was locked and is not any more, because the process is gone.
		require.NoError(t, Write(dir, writeString("half"), func(tmp string) error {
			return os.Link(tmp, filepath.Join(dir, "left-behind")) // Write removes its own name, but not this one
		}))
		require.Equal(t, []string{"left-behind"}, names(t, dir))

		removed, err := RemoveDead(dir, later, time.Minute)

		require.NoError(t, err)
		assert.Equal(t, 1, removed)
		assert.Empty(t, names(t, dir))
	})

	t.Run("a read-only leftover is removed without changing its mode", func(t *testing.T) {
		dir := t.TempDir()
		path := file(t, dir, "readonly")
		final := filepath.Join(t.TempDir(), "published")
		require.NoError(t, os.Chmod(path, 0o444))
		require.NoError(t, os.Link(path, final))
		t.Cleanup(func() { _ = os.Chmod(path, 0o644); _ = os.Chmod(final, 0o644) })

		removed, err := RemoveDead(dir, later, time.Minute)

		require.NoError(t, err)
		assert.Equal(t, 1, removed)
		assert.Empty(t, names(t, dir))
		info, err := os.Stat(final)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o444), info.Mode().Perm())
	})

	t.Run("a file that is gone when it is looked at is skipped, without an error", func(t *testing.T) {
		dir := t.TempDir()
		path := file(t, dir, "finished")
		beforeCleanHook.WithValue(func(name string) { require.NoError(t, os.Remove(name)) }).SetupInTest(t)

		removed, err := RemoveDead(dir, later, time.Minute)

		require.NoError(t, err)
		assert.Zero(t, removed)
		assert.NoFileExists(t, path)
	})

	t.Run("a name that points to another file by the time it is locked is not removed", func(t *testing.T) {
		dir := t.TempDir()
		path := file(t, dir, "reused")
		afterTryLockHook.WithValue(func(name string) { // the writer finished, and another one took the name
			require.NoError(t, os.Remove(name))
			require.NoError(t, os.WriteFile(name, []byte("someone else's"), 0o644))
		}).SetupInTest(t)

		removed, err := RemoveDead(dir, later, time.Minute)

		require.NoError(t, err)
		assert.Zero(t, removed)
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, "someone else's", string(got))
	})

	t.Run("a file changed less than the minimum age ago is left alone", func(t *testing.T) {
		dir := t.TempDir()
		now := time.Now()
		old, recent := file(t, dir, "old"), file(t, dir, "recent")
		require.NoError(t, os.Chtimes(old, now.Add(-time.Hour), now.Add(-time.Hour)))
		require.NoError(t, os.Chtimes(recent, now.Add(-time.Second), now.Add(-time.Second)))

		removed, err := RemoveDead(dir, now, time.Minute)

		require.NoError(t, err)
		assert.Equal(t, 1, removed)
		assert.Equal(t, []string{"recent"}, names(t, dir))
	})

	t.Run("a file that cannot be examined once opened is an error", func(t *testing.T) {
		dir := t.TempDir()
		file(t, dir, "a")
		statErrHook.WithError(errors.New("input/output error")).SetupInTest(t)

		removed, err := RemoveDead(dir, later, time.Minute)

		require.Error(t, err)
		assert.ErrorContains(t, err, "input/output error")
		assert.Zero(t, removed)
		assert.Equal(t, []string{"a"}, names(t, dir))
	})

	t.Run("a lock that fails for another reason than a writer holding it is an error, said once", func(t *testing.T) {
		dir := t.TempDir()
		file(t, dir, "a")
		file(t, dir, "b")
		file(t, dir, "c")
		hookErr := errors.New("locking is not supported here")
		tryLockErrHook.WithError(hookErr).SetupInTest(t)

		removed, err := RemoveDead(dir, later, time.Minute)

		require.Error(t, err)
		assert.ErrorIs(t, err, errCannotLock)
		assert.ErrorIs(t, err, hookErr, "the cause is in the chain too")
		assert.ErrorContains(t, err, "locking is not supported here")
		assert.ErrorContains(t, err, "cannot lock "+filepath.Join(dir, "a"))
		assert.Equal(t, 1, strings.Count(err.Error(), "locking is not supported here"), "the same cause is not repeated for every file")
		assert.Zero(t, removed)
		assert.Equal(t, []string{"a", "b", "c"}, names(t, dir))
	})

	t.Run("a lock that is held is not an error: the file is left alone", func(t *testing.T) {
		dir := t.TempDir()
		path := file(t, dir, "a")
		holder, err := os.Open(path)
		require.NoError(t, err)
		defer holder.Close()
		locked, err := tryLock(holder)
		require.NoError(t, err)
		require.True(t, locked)

		removed, err := RemoveDead(dir, later, time.Minute)

		require.NoError(t, err)
		assert.Zero(t, removed)
		assert.Equal(t, []string{"a"}, names(t, dir))
	})

	t.Run("a directory that is not there has nothing to remove", func(t *testing.T) {
		removed, err := RemoveDead(filepath.Join(t.TempDir(), "missing"), later, time.Minute)

		require.NoError(t, err)
		assert.Zero(t, removed)
	})

	t.Run("a directory in it is left alone", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(dir, "sub"), 0o755))

		removed, err := RemoveDead(dir, later, time.Minute)

		require.NoError(t, err)
		assert.Zero(t, removed)
		assert.Equal(t, []string{"sub"}, names(t, dir))
	})

	t.Run("a path that is not a directory is an error", func(t *testing.T) {
		_, err := RemoveDead(file(t, t.TempDir(), "plain"), later, time.Minute)

		require.Error(t, err)
	})

	t.Run("files that cannot be examined or removed are errors, and each one is tried", func(t *testing.T) {
		dir := t.TempDir()
		a, b := file(t, dir, "a"), file(t, dir, "b")
		require.NoError(t, os.Chmod(a, 0o000))   // cannot be opened
		require.NoError(t, os.Chmod(dir, 0o555)) // b cannot be removed
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755); _ = os.Chmod(a, 0o644) })
		if f, err := os.Open(a); err == nil { // a user that can read and write anyway (root)
			f.Close()
			t.Skip("this user can open any file")
		}

		removed, err := RemoveDead(dir, later, time.Minute)

		require.Error(t, err)
		assert.ErrorContains(t, err, a)
		assert.ErrorContains(t, err, b)
		assert.Zero(t, removed)
		assert.Equal(t, []string{"a", "b"}, names(t, dir))
	})
}
