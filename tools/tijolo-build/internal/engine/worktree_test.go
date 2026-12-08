//go:build !notest

package engine

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/instacart/go-testhooks/testhooks"

	. "github.com/instacart/go-testsetup/testsetup"
)

// errInjector is what the hooks for errors offer: their types are not exported.
type errInjector interface {
	WithError(fakeErr error) testhooks.WithSetup
}

func TestWorktree(t *testing.T) {
	project := Let(t, func(t *testing.T) string { return t.TempDir() })
	tempDir := Let(t, func(t *testing.T) string { return t.TempDir() })
	worktree := Let(t, func(t *testing.T) string { return t.TempDir() })
	write := func(t *testing.T, root, name, content string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
	// assertDenied checks that err is a permission error and that its message says where.
	assertDenied := func(t *testing.T, err error, where string) {
		t.Helper()
		require.Error(t, err)
		assert.ErrorIs(t, err, fs.ErrPermission)
		assert.Contains(t, err.Error(), "permission denied")
		assert.Contains(t, err.Error(), where)
	}
	// lock makes a path unusable until the end of the test.
	lock := func(t *testing.T, path string, mode os.FileMode) {
		t.Helper()
		if os.Geteuid() == 0 {
			t.Skip("permissions do not apply to root")
		}
		require.NoError(t, os.Chmod(path, mode))
		t.Cleanup(func() { _ = os.Chmod(path, 0o755) })
	}

	t.Run("newWorktree", func(t *testing.T) {
		t.Run("a temporary directory that does not exist is an error", func(t *testing.T) {
			RunSetup(t)
			_, _, err := newWorktree(filepath.Join(tempDir(), "missing"))
			require.Error(t, err)
		})

		t.Run("a failure to make the worktree is an error and removes what was made", func(t *testing.T) {
			RunSetup(t)
			mkWorktreeErrHook.WithError(errors.New("no space")).SetupInTest(t)

			_, _, err := newWorktree(tempDir())

			require.Error(t, err)
			assert.Contains(t, err.Error(), "no space")
			entries, readErr := os.ReadDir(tempDir())
			require.NoError(t, readErr)
			assert.Empty(t, entries)
		})
	})

	t.Run("copyInputs", func(t *testing.T) {
		t.Run("an input that cannot be looked at is an error naming it", func(t *testing.T) {
			RunSetup(t)
			write(t, project(), "locked/x", "x")
			lock(t, filepath.Join(project(), "locked"), 0)

			err := copyInputs(project(), worktree(), []string{"locked/x"})

			assertDenied(t, err, "locked")
			assert.Contains(t, err.Error(), "input locked/x")
		})

		t.Run("a directory with something that cannot be read is an error", func(t *testing.T) {
			RunSetup(t)
			write(t, project(), "src/ok", "ok")
			write(t, project(), "src/locked/x", "x")
			lock(t, filepath.Join(project(), "src", "locked"), 0)

			assertDenied(t, copyInputs(project(), worktree(), []string{"src"}), "locked")
		})

		t.Run("a file that cannot be read is an error", func(t *testing.T) {
			RunSetup(t)
			write(t, project(), "secret", "x")
			lock(t, filepath.Join(project(), "secret"), 0)

			err := copyInputs(project(), worktree(), []string{"secret"})

			assertDenied(t, err, "secret")
			assert.NoFileExists(t, filepath.Join(worktree(), "secret"), "nothing half copied is left under that name")
		})

		t.Run("a path that a directory and a file inside it both provide is an error, not an overwrite", func(t *testing.T) {
			RunSetup(t)
			write(t, project(), "src/x.txt", "3")

			err := copyInputs(project(), worktree(), []string{"src", "src/x.txt"})

			require.Error(t, err)
			assert.Contains(t, err.Error(), "src/x.txt is given twice")
		})

		t.Run("something that is not a file or a directory is an error", func(t *testing.T) {
			RunSetup(t)
			require.NoError(t, os.MkdirAll(filepath.Join(project(), "src"), 0o755))
			require.NoError(t, syscall.Mkfifo(filepath.Join(project(), "src", "pipe"), 0o644))

			err := copyInputs(project(), worktree(), []string{"src"})

			require.Error(t, err)
			assert.Contains(t, err.Error(), "src/pipe is not a regular file or a directory")
		})
	})

	t.Run("the steps of a copy that nothing but a failing disk breaks", func(t *testing.T) {
		hooks := map[string]errInjector{
			"looking at a file":    copyInfoErrHook,
			"making its directory": copyMkdirErrHook,
			"opening the target":   copyOpenErrHook,
			"copying the content":  copyCopyErrHook,
		}
		for name, hook := range hooks {
			t.Run(name, func(t *testing.T) {
				RunSetup(t)
				write(t, project(), "src/f", "x")
				hook.WithError(errors.New("disk trouble")).SetupInTest(t)

				err := copyInputs(project(), worktree(), []string{"src"})

				require.Error(t, err)
				assert.Contains(t, err.Error(), "disk trouble")
			})
		}
	})

	t.Run("a failure to write the ignore file is an error and nothing is staged", func(t *testing.T) {
		RunSetup(t)
		write(t, worktree(), "f", "x")
		ignoreWriteErrHook.WithError(errors.New("disk full")).SetupInTest(t)

		err := extractOutputs(worktree(), project(), "t", []string{"f"})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "disk full")
		entries, readErr := os.ReadDir(filepath.Join(project(), "tj-out"))
		require.NoError(t, readErr)
		assert.Len(t, entries, 1, "only the (empty) ignore file, no staging directory")
	})

	t.Run("the outputs of another target", func(t *testing.T) {
		t.Run("land in the worktree at their own relative paths", func(t *testing.T) {
			RunSetup(t)
			write(t, project(), "tj-out/gen/a.txt", "A")
			write(t, project(), "tj-out/gen/sub/b.txt", "B")
			write(t, project(), "src.txt", "S")

			require.NoError(t, copyInputs(project(), worktree(), []string{"src.txt", ":gen"}))

			for name, want := range map[string]string{"src.txt": "S", "a.txt": "A", "sub/b.txt": "B"} {
				got, err := os.ReadFile(filepath.Join(worktree(), filepath.FromSlash(name)))
				require.NoError(t, err)
				assert.Equal(t, want, string(got), name)
			}
		})

		t.Run("that did not run before are an error", func(t *testing.T) {
			RunSetup(t)

			err := copyInputs(project(), worktree(), []string{":gen"})

			require.Error(t, err)
			assert.Contains(t, err.Error(), "the outputs of target gen are not in tj-out/gen: it did not run before")
			assert.Contains(t, err.Error(), "input :gen")
		})
	})

	t.Run("a path that two targets provide is an error, not an overwrite", func(t *testing.T) {
		RunSetup(t)
		write(t, project(), "tj-out/one/x.txt", "1")
		write(t, project(), "tj-out/two/x.txt", "2")

		err := copyInputs(project(), worktree(), []string{":one", ":two"})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "x.txt is given twice")
	})

	t.Run("extractOutputs", func(t *testing.T) {
		out := func() string { return filepath.Join(project(), "tj-out") }

		t.Run("a project directory that cannot be written is an error", func(t *testing.T) {
			RunSetup(t)
			write(t, worktree(), "f", "x")
			lock(t, project(), 0o555)

			err := extractOutputs(worktree(), project(), "t", []string{"f"})

			assertDenied(t, err, "tj-out")
			assert.NoDirExists(t, out())
		})

		t.Run("a tj-out that cannot be written is an error, with or without its ignore file", func(t *testing.T) {
			RunSetup(t)
			write(t, worktree(), "f", "x")
			require.NoError(t, os.MkdirAll(out(), 0o755))
			lock(t, out(), 0o555)

			// No ignore file yet: creating it fails, and nothing else was made.
			assertDenied(t, extractOutputs(worktree(), project(), "t", []string{"f"}), ".gitignore")
			assert.NoFileExists(t, filepath.Join(out(), ".gitignore"))

			// With the ignore file there, it is the staging directory that cannot be made.
			require.NoError(t, os.Chmod(out(), 0o755))
			write(t, out(), ".gitignore", "*\n")
			require.NoError(t, os.Chmod(out(), 0o555))
			assertDenied(t, extractOutputs(worktree(), project(), "t", []string{"f"}), ".t-") // the staging directory
			got, err := os.ReadFile(filepath.Join(out(), ".gitignore"))
			require.NoError(t, err)
			assert.Equal(t, "*\n", string(got))
			entries, err := os.ReadDir(out())
			require.NoError(t, err)
			assert.Len(t, entries, 1, "no staging directory")
		})

		t.Run("an output with something that cannot be read is an error", func(t *testing.T) {
			RunSetup(t)
			write(t, worktree(), "d/ok", "ok")
			write(t, worktree(), "d/locked/x", "x")
			lock(t, filepath.Join(worktree(), "d", "locked"), 0)

			assertDenied(t, extractOutputs(worktree(), project(), "t", []string{"d"}), "locked")
			assert.NoDirExists(t, filepath.Join(out(), "t"))
		})

		t.Run("an output that cannot be looked at is an error naming it", func(t *testing.T) {
			RunSetup(t)
			write(t, worktree(), "locked/x", "x")
			lock(t, filepath.Join(worktree(), "locked"), 0)

			err := extractOutputs(worktree(), project(), "t", []string{"locked/x"})

			require.Error(t, err)
			assert.Contains(t, err.Error(), "output locked/x")
		})

		t.Run("old outputs that cannot be removed are an error and stay", func(t *testing.T) {
			RunSetup(t)
			write(t, worktree(), "f", "new")
			write(t, out(), "t/ro/old", "old")
			lock(t, filepath.Join(out(), "t", "ro"), 0o555)

			err := extractOutputs(worktree(), project(), "t", []string{"f"})

			assertDenied(t, err, "ro")
			assert.FileExists(t, filepath.Join(out(), "t", "ro", "old"))
			entries, readErr := os.ReadDir(out())
			require.NoError(t, readErr)
			var names []string
			for _, e := range entries {
				names = append(names, e.Name())
			}
			assert.ElementsMatch(t, []string{".gitignore", "t"}, names, "the staging directory was cleaned up")
		})

		t.Run("two outputs that give the same file are an error, as a safety net behind the config check", func(t *testing.T) {
			RunSetup(t)
			write(t, worktree(), "dist/all.txt", "x")

			err := extractOutputs(worktree(), project(), "t", []string{"dist", "dist/all.txt"})

			require.Error(t, err)
			assert.Contains(t, err.Error(), "dist/all.txt is given twice")
			assert.NoDirExists(t, filepath.Join(out(), "t"))
		})

		t.Run("a failure to prepare or to move the staging directory is an error", func(t *testing.T) {
			for name, hook := range map[string]errInjector{"chmod": stagingChmodErrHook, "rename": renameErrHook} {
				t.Run(name, func(t *testing.T) {
					RunSetup(t)
					write(t, worktree(), "f", "x")
					hook.WithError(errors.New("boom")).SetupInTest(t)

					err := extractOutputs(worktree(), project(), "t", []string{"f"})

					require.Error(t, err)
					assert.Contains(t, err.Error(), "boom")
				})
			}
		})
	})
}
