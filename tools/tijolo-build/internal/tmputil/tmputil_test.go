//go:build (linux || darwin || freebsd || netbsd || openbsd || dragonfly) && !notest

package tmputil

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/instacart/go-testhooks/testhooks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// names lists what is in dir.
func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	return got
}

// writeString is a write function that writes s.
func writeString(s string) func(io.Writer) error {
	return func(w io.Writer) error {
		_, err := io.WriteString(w, s)
		return err
	}
}

// moveTo is a promote function that renames the file to name.
func moveTo(name string) func(string) error {
	return func(tmp string) error { return os.Rename(tmp, name) }
}

func TestWrite(t *testing.T) {
	t.Run("the bytes are in the file that promote moves, and nothing is left in the directory", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "tmp")
		final := filepath.Join(t.TempDir(), "final")

		err := Write(dir, writeString("hello"), moveTo(final))

		require.NoError(t, err)
		got, err := os.ReadFile(final)
		require.NoError(t, err)
		assert.Equal(t, "hello", string(got))
		assert.Empty(t, names(t, dir))
	})

	t.Run("a promote that links leaves the temporary name to be removed by Write", func(t *testing.T) {
		dir := t.TempDir()
		final := filepath.Join(t.TempDir(), "final")

		err := Write(dir, writeString("hello"), func(tmp string) error { return os.Link(tmp, final) })

		require.NoError(t, err)
		assert.FileExists(t, final)
		assert.Empty(t, names(t, dir))
	})

	t.Run("the file is locked while it is written and moved, and not any more afterwards", func(t *testing.T) {
		dir := t.TempDir()
		final := filepath.Join(t.TempDir(), "final")
		// tryLock opens the file again, as a cleaner would, and tries to lock it.
		tryLock := func(name string) error {
			f, err := os.Open(name)
			require.NoError(t, err)
			defer f.Close()
			return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		}
		var duringWrite, duringPromote error

		err := Write(dir, func(w io.Writer) error {
			duringWrite = tryLock(w.(*os.File).Name())
			_, err := io.WriteString(w, "x")
			return err
		}, func(name string) error {
			duringPromote = tryLock(name)
			return os.Rename(name, final)
		})

		require.NoError(t, err)
		assert.ErrorIs(t, duringWrite, syscall.EWOULDBLOCK, "locked while it is written")
		assert.ErrorIs(t, duringPromote, syscall.EWOULDBLOCK, "locked while it is moved")
		assert.NoError(t, tryLock(final), "not locked after Write returns")
	})

	t.Run("a write that fails stops everything, and leaves nothing", func(t *testing.T) {
		dir := t.TempDir()
		calls := 0
		promoted := false

		err := Write(dir, func(io.Writer) error { calls++; return errors.New("the source failed") }, func(string) error { promoted = true; return nil })

		require.Error(t, err)
		assert.Contains(t, err.Error(), "the source failed")
		assert.Equal(t, 1, calls)
		assert.False(t, promoted)
		assert.Empty(t, names(t, dir))
	})

	t.Run("a promote that fails is the error, and leaves nothing", func(t *testing.T) {
		dir := t.TempDir()
		calls := 0

		err := Write(dir, writeString("x"), func(string) error { calls++; return errors.New("cannot move it") })

		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot move it")
		assert.Equal(t, 1, calls)
		assert.Empty(t, names(t, dir))
	})

	t.Run("a failing sync, or a failing lock, is the error and leaves nothing", func(t *testing.T) {
		for name, hook := range map[string]interface {
			WithError(error) testhooks.WithSetup
		}{"sync": syncErrHook, "lock": lockErrHook} {
			t.Run(name, func(t *testing.T) {
				dir := t.TempDir()
				hook.WithError(errors.New("disk trouble")).SetupInTest(t)

				err := Write(dir, writeString("x"), func(string) error { t.Fatal("promoted"); return nil })

				require.Error(t, err)
				assert.Contains(t, err.Error(), "disk trouble")
				assert.Empty(t, names(t, dir))
			})
		}
	})

	t.Run("a lock that cannot be taken leaves the file, unless locks are not supported at all", func(t *testing.T) {
		dir := t.TempDir()
		tryLockErrHook.WithError(syscall.ENOLCK).SetupInTest(t)

		err := Write(dir, writeString("x"), func(string) error { t.Fatal("promoted"); return nil })

		require.ErrorIs(t, err, syscall.ENOLCK)
		assert.Len(t, names(t, dir), 1, "it may be locked by another process: a cleaner removes it when it is not")

		other := t.TempDir()
		tryLockErrHook.WithError(syscall.EOPNOTSUPP).SetupInTest(t)

		err = Write(other, writeString("x"), func(string) error { t.Fatal("promoted"); return nil })

		require.ErrorIs(t, err, errUnsupported)
		assert.Empty(t, names(t, other))
	})

	t.Run("a directory that cannot be made, or a file that cannot be created, is an error", func(t *testing.T) {
		parent := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(parent, "file"), []byte("x"), 0o644))
		require.Error(t, Write(filepath.Join(parent, "file", "tmp"), writeString("x"), moveTo("")), "under a file")

		dir := filepath.Join(t.TempDir(), "tmp")
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.Chmod(dir, 0o555))
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		if f, err := os.Create(filepath.Join(dir, "probe")); err == nil { // a user that can write anyway (root)
			f.Close()
			t.Skip("this user can write to a read-only directory")
		}
		require.Error(t, Write(dir, writeString("x"), moveTo("")), "a read-only directory")
	})

	t.Run("a file that a cleaner removed before it was locked is made again", func(t *testing.T) {
		dir := t.TempDir()
		final := filepath.Join(t.TempDir(), "final")
		calls := 0
		afterCreateHook.WithValue(func(name string) {
			calls++
			if calls == 1 {
				require.NoError(t, os.Remove(name)) // what a cleaner does to a file nobody has locked yet
			}
		}).SetupInTest(t)

		err := Write(dir, writeString("again"), moveTo(final))

		require.NoError(t, err)
		assert.Equal(t, 2, calls)
		got, err := os.ReadFile(final)
		require.NoError(t, err)
		assert.Equal(t, "again", string(got))
		assert.Empty(t, names(t, dir))
	})

	t.Run("a file that a cleaner holds the lock of is given up, and another one is made", func(t *testing.T) {
		dir := t.TempDir()
		final := filepath.Join(t.TempDir(), "final")
		calls := 0
		afterCreateHook.WithValue(func(name string) {
			calls++
			if calls == 1 { // a cleaner that has taken the file and is about to remove it
				cleaner, err := os.Open(name)
				require.NoError(t, err)
				t.Cleanup(func() { cleaner.Close() })
				require.NoError(t, syscall.Flock(int(cleaner.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
			}
		}).SetupInTest(t)

		err := Write(dir, writeString("again"), moveTo(final))

		require.NoError(t, err)
		assert.Equal(t, 2, calls)
		got, err := os.ReadFile(final)
		require.NoError(t, err)
		assert.Equal(t, "again", string(got))
	})

	t.Run("a cleaner that keeps taking the files is an error in the end, and nothing waits", func(t *testing.T) {
		dir := t.TempDir()
		calls := 0
		afterCreateHook.WithValue(func(name string) {
			calls++
			cleaner, err := os.Open(name)
			require.NoError(t, err)
			t.Cleanup(func() { cleaner.Close() })
			require.NoError(t, syscall.Flock(int(cleaner.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
		}).SetupInTest(t)

		err := Write(dir, writeString("x"), moveTo(""))

		require.Error(t, err)
		assert.Contains(t, err.Error(), "were taken by a cleaner as fast as they were made")
		assert.Equal(t, attempts, calls)
	})

	t.Run("a lock that fails says which file and what the file system needs", func(t *testing.T) {
		f, err := os.CreateTemp(t.TempDir(), "x")
		require.NoError(t, err)
		require.NoError(t, f.Close()) // locking a closed file fails

		locked, err := tryLock(f)

		require.Error(t, err)
		assert.False(t, locked)
		assert.Contains(t, err.Error(), "cannot lock "+f.Name()+" (the file system must support flock)")
	})

	t.Run("several writers at once all succeed and leave nothing", func(t *testing.T) {
		dir := t.TempDir()
		finals := t.TempDir()
		var wg sync.WaitGroup
		errs := make(chan error, 16)
		for i := range 16 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs <- Write(dir, writeString(strings.Repeat("x", i)), moveTo(filepath.Join(finals, strings.Repeat("f", i+1))))
			}()
		}
		wg.Wait()
		close(errs)

		for err := range errs {
			require.NoError(t, err)
		}
		assert.Len(t, names(t, finals), 16)
		assert.Empty(t, names(t, dir))
	})
}
