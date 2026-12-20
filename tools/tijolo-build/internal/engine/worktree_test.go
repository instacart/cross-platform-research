//go:build !notest

package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/instacart/go-testhooks/testhooks"

	. "github.com/instacart/go-testsetup/testsetup"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/fskey"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/tmputil"
)

// dirExists says whether path is a directory.
func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// dirNames lists what is in dir.
func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// errOf drops the manifest of a call that returns a manifest and an error.
func errOf(_ manifest.Manifest, err error) error { return err }

// errInjector is what the hooks for errors offer: their types are not exported.
type errInjector interface {
	WithError(fakeErr error) testhooks.WithSetup
}

// userDirOf is the directory of the current user under tempDir.
func userDirOf(t *testing.T, tempDir string) string {
	t.Helper()
	return filepath.Join(tempDir, "tj-"+strconv.Itoa(os.Getuid()))
}

// runsDirOf is the directory that holds the runs of the current user.
func runsDirOf(t *testing.T, tempDir string) string {
	t.Helper()
	return filepath.Join(userDirOf(t, tempDir), runsDirName)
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

	// lockFile is the lock file of the target in the staging directory of the
	// project; its staging directory is stagingOf of it.
	lockFile := func(target string) string { return filepath.Join(stagingDir(project()), target) }

	// makeLockFile makes the lock file of the target, which nobody holds.
	makeLockFile := func(t *testing.T, target string) {
		t.Helper()
		write(t, stagingDir(project()), target, "")
	}

	t.Run("newRunDir", func(t *testing.T) {
		t.Run("makes a private directory with a marker that holds the process id", func(t *testing.T) {
			RunSetup(t)

			rd, err := newRunDir(tempDir(), false)

			require.NoError(t, err)
			userDir := filepath.Join(tempDir(), "tj-"+strconv.Itoa(os.Getuid()))
			assert.Equal(t, filepath.Join(userDir, "runs"), filepath.Dir(rd.path), "<temp>/tj-<uid>/runs/<random>")
			info, err := os.Stat(userDir)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
			assert.Equal(t, rd.path+".json", rd.marker, "the marker is next to the directory, <random>.json")
			data, err := os.ReadFile(rd.marker)
			require.NoError(t, err)
			var marker runMarker
			require.NoError(t, json.Unmarshal(data, &marker))
			assert.Equal(t, runMarker{Format: markerFormat, PID: os.Getpid(), Host: thisHost(), Started: marker.Started}, marker)
			assert.WithinDuration(t, time.Now(), marker.Started, 10*time.Second, "it records when the run started")
		})

		t.Run("the start time recorded in the marker can be chosen", func(t *testing.T) {
			RunSetup(t)
			then := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
			nowHook.WithValue(then).SetupInTest(t)

			rd, err := newRunDir(tempDir(), true)

			require.NoError(t, err)
			marker, ok := readMarker(rd.marker)
			require.True(t, ok)
			assert.True(t, marker.Keep)
			assert.True(t, marker.Started.Equal(then))
		})

		t.Run("a failure to make the runs directory is an error", func(t *testing.T) {
			RunSetup(t)
			mkRunsDirErrHook.WithError(errors.New("no space")).SetupInTest(t)

			_, err := newRunDir(tempDir(), false)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "no space")
		})

		t.Run("a failure to create the marker is an error and no directory is made", func(t *testing.T) {
			RunSetup(t)
			markerCreateErrHook.WithError(errors.New("no space")).SetupInTest(t)

			_, err := newRunDir(tempDir(), false)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "no space")
			entries, readErr := os.ReadDir(runsDirOf(t, tempDir()))
			require.NoError(t, readErr)
			assert.Empty(t, entries, "no marker and no directory are left")
		})

		t.Run("a temporary directory that is not given or does not exist is an error", func(t *testing.T) {
			RunSetup(t)

			_, err := newRunDir("", false)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "Options.TempDir is empty")

			_, err = newRunDir(filepath.Join(tempDir(), "missing"), false)
			require.Error(t, err)
		})

		t.Run("a failure to write the marker is an error and removes what was made", func(t *testing.T) {
			RunSetup(t)
			markerErrHook.WithError(errors.New("no space")).SetupInTest(t)

			_, err := newRunDir(tempDir(), false)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "no space")
			entries, readErr := os.ReadDir(runsDirOf(t, tempDir()))
			require.NoError(t, readErr)
			assert.Empty(t, entries)
		})

		t.Run("the runs of one user share one directory", func(t *testing.T) {
			RunSetup(t)

			first, err := newRunDir(tempDir(), false)
			require.NoError(t, err)
			second, err := newRunDir(tempDir(), false)
			require.NoError(t, err)

			assert.Equal(t, filepath.Dir(first.path), filepath.Dir(second.path))
			assert.NotEqual(t, first.path, second.path)
		})

		t.Run("the directory of the user must be a private directory of the user", func(t *testing.T) {
			RunSetup(t)
			userDir := userDirOf(t, tempDir())

			require.NoError(t, os.Mkdir(userDir, 0o755))
			_, err := newRunDir(tempDir(), false)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "must be private to the current user")

			require.NoError(t, os.Remove(userDir))
			require.NoError(t, os.Symlink(t.TempDir(), userDir))
			_, err = newRunDir(tempDir(), false)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "is not a directory")

			require.NoError(t, os.Remove(userDir))
			require.NoError(t, os.WriteFile(userDir, nil, 0o600))
			_, err = newRunDir(tempDir(), false)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "is not a directory")
		})

		t.Run("a directory that belongs to another user is refused", func(t *testing.T) {
			RunSetup(t)
			// the code looks for the directory of another uid, which is ours on disk,
			// so it exists with the right mode and the wrong owner
			other := os.Getuid() + 1
			uidHook.WithValue(other).SetupInTest(t)
			require.NoError(t, os.Mkdir(filepath.Join(tempDir(), "tj-"+strconv.Itoa(other)), 0o700))

			_, err := newRunDir(tempDir(), false)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "belongs to another user")
		})

		t.Run("a failure to make the directory of the user is an error", func(t *testing.T) {
			RunSetup(t)
			mkUserDirErrHook.WithError(errors.New("no space")).SetupInTest(t)

			_, err := newRunDir(tempDir(), false)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "no space")
		})

		t.Run("a failure to look at the directory of the user is an error", func(t *testing.T) {
			RunSetup(t)
			statUserDirErrHook.WithError(errors.New("gone")).SetupInTest(t)

			_, err := newRunDir(tempDir(), false)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "gone")
		})

		t.Run("a failure to make the directory of the run is an error and removes the marker that was made first", func(t *testing.T) {
			RunSetup(t)
			mkRunDirErrHook.WithError(errors.New("no space")).SetupInTest(t)

			_, err := newRunDir(tempDir(), false)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "no space")
			entries, readErr := os.ReadDir(runsDirOf(t, tempDir()))
			require.NoError(t, readErr)
			for _, e := range entries {
				// (the hook replaces the error after the directory was really made, which a real failure does not do)
				assert.False(t, strings.HasSuffix(e.Name(), markerSuffix), "the marker that was made first is removed: %s", e.Name())
			}
		})
	})

	t.Run("newWorktree", func(t *testing.T) {
		t.Run("an action gets a numbered directory, with a worktree.json that names its target", func(t *testing.T) {
			RunSetup(t)
			rd, err := newRunDir(tempDir(), false)
			require.NoError(t, err)

			first, _, err := rd.newWorktree("app")
			require.NoError(t, err)
			second, _, err := rd.newWorktree("app")
			require.NoError(t, err)
			other, _, err := rd.newWorktree("lib")
			require.NoError(t, err)

			assert.Equal(t, filepath.Join(rd.path, "1", "worktree"), first)
			assert.Equal(t, filepath.Join(rd.path, "2", "worktree"), second, "a target can have several actions")
			assert.Equal(t, filepath.Join(rd.path, "3", "worktree"), other)
			for n, target := range map[string]string{"1": "app", "2": "app", "3": "lib"} {
				data, err := os.ReadFile(filepath.Join(rd.path, n, "worktree.json"))
				require.NoError(t, err)
				assert.JSONEq(t, `{"target": "`+target+`"}`, string(data))
			}
		})

		t.Run("remove deletes the directory of the action and close the run directory", func(t *testing.T) {
			RunSetup(t)
			rd, err := newRunDir(tempDir(), false)
			require.NoError(t, err)
			worktree, remove, err := rd.newWorktree("app")
			require.NoError(t, err)

			require.NoError(t, remove())
			assert.NoDirExists(t, filepath.Dir(worktree))
			assert.DirExists(t, rd.path)

			require.NoError(t, rd.close())
			assert.NoDirExists(t, rd.path)
		})

		t.Run("with keep, remove and close leave everything in place", func(t *testing.T) {
			RunSetup(t)
			rd, err := newRunDir(tempDir(), true)
			require.NoError(t, err)
			worktree, remove, err := rd.newWorktree("app")
			require.NoError(t, err)

			require.NoError(t, remove())
			require.NoError(t, rd.close())

			assert.DirExists(t, worktree)
			assert.FileExists(t, rd.marker)
		})

		t.Run("close removes the marker after the directory, and keeps it when the directory cannot be removed", func(t *testing.T) {
			RunSetup(t)
			rd, err := newRunDir(tempDir(), false)
			require.NoError(t, err)
			closeDirErrHook.WithError(errors.New("busy")).SetupInTest(t)

			err = rd.close()

			require.Error(t, err)
			assert.Contains(t, err.Error(), "busy")
			assert.FileExists(t, rd.marker, "the marker outlives the directory, so a cleanup can find the run again")
		})

		t.Run("a failure to remove the marker names the marker, not the directory that is gone", func(t *testing.T) {
			RunSetup(t)
			rd, err := newRunDir(tempDir(), false)
			require.NoError(t, err)
			removeMarkerErrHook.WithError(errors.New("busy")).SetupInTest(t)

			err = rd.close()

			require.Error(t, err)
			assert.Contains(t, err.Error(), "cannot remove the marker "+rd.marker)
			assert.NoDirExists(t, rd.path, "the directory is gone, the marker is what is left")
		})

		t.Run("a failure to make the directory of the action is an error", func(t *testing.T) {
			RunSetup(t)
			rd, err := newRunDir(tempDir(), false)
			require.NoError(t, err)
			mkActionDirErrHook.WithError(errors.New("no space")).SetupInTest(t)

			_, _, err = rd.newWorktree("app")

			require.Error(t, err)
			assert.Contains(t, err.Error(), "no space")
		})

		t.Run("a failure to write worktree.json is an error and removes the directory of the action", func(t *testing.T) {
			RunSetup(t)
			rd, err := newRunDir(tempDir(), false)
			require.NoError(t, err)
			infoErrHook.WithError(errors.New("no space")).SetupInTest(t)

			_, _, err = rd.newWorktree("app")

			require.Error(t, err)
			assert.Contains(t, err.Error(), "no space")
			assert.NoDirExists(t, filepath.Join(rd.path, "1"))
		})

		t.Run("a failure to make the worktree is an error and removes the directory of the action", func(t *testing.T) {
			RunSetup(t)
			rd, err := newRunDir(tempDir(), false)
			require.NoError(t, err)
			mkWorktreeErrHook.WithError(errors.New("no space")).SetupInTest(t)

			_, _, err = rd.newWorktree("app")

			require.Error(t, err)
			assert.Contains(t, err.Error(), "no space")
			assert.NoDirExists(t, filepath.Join(rd.path, "1"))
		})
	})

	t.Run("copyInputs", func(t *testing.T) {
		t.Run("a copy has the permission of a plain file or of an executable, whatever the original had", func(t *testing.T) {
			RunSetup(t)
			write(t, project(), "private", "p")
			write(t, project(), "script", "s")
			require.NoError(t, os.Chmod(filepath.Join(project(), "private"), 0o600))
			require.NoError(t, os.Chmod(filepath.Join(project(), "script"), 0o710))

			require.NoError(t, copyInputs(project(), worktree(), []string{"private", "script"}))

			for name, want := range map[string]os.FileMode{"private": 0o644, "script": 0o755} {
				info, err := os.Stat(filepath.Join(worktree(), name))
				require.NoError(t, err)
				assert.Equal(t, want, info.Mode().Perm(), name)
			}
		})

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

		t.Run("a directory with no files in it is not copied, and one with files in it is", func(t *testing.T) {
			RunSetup(t)
			require.NoError(t, os.MkdirAll(filepath.Join(project(), "src", "empty"), 0o755))
			require.NoError(t, os.MkdirAll(filepath.Join(project(), "src", "nested", "empty"), 0o755))
			write(t, project(), "src/full/f", "x")

			require.NoError(t, copyInputs(project(), worktree(), []string{"src"}))

			assert.FileExists(t, filepath.Join(worktree(), "src", "full", "f"))
			assert.NoDirExists(t, filepath.Join(worktree(), "src", "empty"))
			assert.NoDirExists(t, filepath.Join(worktree(), "src", "nested"))
		})

		t.Run("the outputs of another target are copied without its directories that have no files", func(t *testing.T) {
			RunSetup(t)
			outRoot := filepath.Join(project(), outDir)
			write(t, outRoot, "dep/full/f", "x")
			require.NoError(t, os.MkdirAll(filepath.Join(outRoot, "dep", "left", "by", "an", "earlier", "version"), 0o755))

			require.NoError(t, copyInputs(project(), worktree(), []string{":dep"}))

			assert.FileExists(t, filepath.Join(worktree(), "full", "f"))
			assert.NoDirExists(t, filepath.Join(worktree(), "left"))
		})

		t.Run("an input that is a directory with no files gives an empty worktree", func(t *testing.T) {
			RunSetup(t)
			require.NoError(t, os.MkdirAll(filepath.Join(project(), "src"), 0o755))

			require.NoError(t, copyInputs(project(), worktree(), []string{"src"}))

			entries, err := os.ReadDir(worktree())
			require.NoError(t, err)
			assert.Empty(t, entries)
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

		_, err := extractOutputs(context.Background(), io.Discard, worktree(), project(), "t", []string{"f"}, nil)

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

		t.Run("it returns the key of the outputs, made from what was collected", func(t *testing.T) {
			RunSetup(t)
			write(t, worktree(), "d/f", "hello")
			write(t, worktree(), "g", "other")
			want, err := fskey.ManifestFromPaths(os.DirFS(worktree()), []string{"d", "g"})
			require.NoError(t, err)
			wantKey, err := want.Key()
			require.NoError(t, err)

			write(t, out(), "t/stale", "left by an earlier run, or by another tj")

			got, err := extractOutputs(context.Background(), io.Discard, worktree(), project(), "t", []string{"d", "g"}, nil)

			require.NoError(t, err)
			gotKey, err := got.Key()
			require.NoError(t, err)
			assert.Equal(t, wantKey, gotKey, "the key is of the collected files, not of what was in tj-out")
		})

		t.Run("a target without outputs has the key of the empty fileset, and its old outputs are removed", func(t *testing.T) {
			RunSetup(t)
			require.NoError(t, os.MkdirAll(filepath.Join(out(), "t"), 0o755))
			write(t, out(), "t/old", "x")

			got, err := extractOutputs(context.Background(), io.Discard, worktree(), project(), "t", nil, nil)

			require.NoError(t, err)
			gotKey, err := got.Key()
			require.NoError(t, err)
			assert.Equal(t, "d:040000:6bb5d7d303a904057df9c5b5d54ec9b459b6d067ce50f36a362e9deefd625843", gotKey.String())
			assert.NoDirExists(t, filepath.Join(out(), "t"))
		})

		t.Run("a declared output that is a directory with no files has nothing to collect", func(t *testing.T) {
			RunSetup(t)
			require.NoError(t, os.MkdirAll(filepath.Join(worktree(), "d", "empty"), 0o755))

			got, err := extractOutputs(context.Background(), io.Discard, worktree(), project(), "t", []string{"d"}, nil)

			require.NoError(t, err)
			assert.Empty(t, got.Entries)
			assert.DirExists(t, filepath.Join(out(), "t"), "the outputs are there, and empty")
			assert.NoDirExists(t, filepath.Join(out(), "t", "d"))
		})

		t.Run("keep is called with the staged copy and its manifest, before the outputs are moved into tj-out", func(t *testing.T) {
			RunSetup(t)
			write(t, worktree(), "d/f", "hello")
			var gotDir string
			var gotPaths []string
			var movedWhenCalled bool
			keep := func(dir string, m manifest.Manifest) error {
				gotDir = dir
				for path := range m.Entries {
					gotPaths = append(gotPaths, path)
				}
				_, err := os.Stat(filepath.Join(dir, "d", "f"))
				require.NoError(t, err, "the files are in the directory it is given")
				movedWhenCalled = dirExists(filepath.Join(out(), "t"))
				return nil
			}

			_, err := extractOutputs(context.Background(), io.Discard, worktree(), project(), "t", []string{"d"}, keep)

			require.NoError(t, err)
			assert.Equal(t, []string{"d/f"}, gotPaths)
			assert.False(t, movedWhenCalled, "tj-out/t did not exist yet")
			assert.NotEqual(t, filepath.Join(out(), "t"), gotDir)
			assert.FileExists(t, filepath.Join(out(), "t", "d", "f"))
		})

		t.Run("a keep that fails fails the target and leaves the old outputs", func(t *testing.T) {
			RunSetup(t)
			write(t, worktree(), "f", "new")
			write(t, out(), "t/old", "x")

			_, err := extractOutputs(context.Background(), io.Discard, worktree(), project(), "t", []string{"f"}, func(string, manifest.Manifest) error { return errors.New("cache is full") })

			require.Error(t, err)
			assert.Contains(t, err.Error(), "cache is full")
			assert.FileExists(t, filepath.Join(out(), "t", "old"))
			assert.NoFileExists(t, filepath.Join(out(), "t", "f"))
		})

		t.Run("keep is called for a target without outputs too, with an empty manifest, and a failing keep leaves the old outputs", func(t *testing.T) {
			RunSetup(t)
			write(t, out(), "t/old", "x")
			calls := 0
			keep := func(_ string, m manifest.Manifest) error {
				calls++
				assert.Empty(t, m.Entries)
				return errors.New("cache is full")
			}

			_, err := extractOutputs(context.Background(), io.Discard, worktree(), project(), "t", nil, keep)

			require.Error(t, err)
			assert.Equal(t, 1, calls)
			assert.FileExists(t, filepath.Join(out(), "t", "old"))
		})

		t.Run("old outputs that cannot be removed are an error, also for a target without outputs", func(t *testing.T) {
			RunSetup(t)
			write(t, out(), "t/old", "x")
			lock(t, filepath.Join(out(), "t"), 0o555)

			assertDenied(t, errOf(extractOutputs(context.Background(), io.Discard, worktree(), project(), "t", nil, nil)), "old")
		})

		t.Run("an output named so that a manifest cannot hold it is an error, and the old outputs stay", func(t *testing.T) {
			RunSetup(t)
			write(t, worktree(), "d/a\\b", "x")
			write(t, out(), "t/old", "x")

			_, err := extractOutputs(context.Background(), io.Discard, worktree(), project(), "t", []string{"d"}, nil)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "cannot make the key of its outputs")
			assert.FileExists(t, filepath.Join(out(), "t", "old"))
		})

		t.Run("manifestOfDir reports what it cannot read", func(t *testing.T) {
			RunSetup(t)
			write(t, worktree(), "f", "x")
			if err := os.Symlink("f", filepath.Join(worktree(), "link")); err != nil {
				t.Skipf("this system cannot make a symlink: %v", err)
			}

			_, err := manifestOfDir(worktree())

			require.Error(t, err)
			assert.Contains(t, err.Error(), "cannot read its outputs")
		})

		t.Run("a project directory that cannot be written is an error", func(t *testing.T) {
			RunSetup(t)
			write(t, worktree(), "f", "x")
			lock(t, project(), 0o555)

			_, err := extractOutputs(context.Background(), io.Discard, worktree(), project(), "t", []string{"f"}, nil)

			assertDenied(t, err, "tj-out")
			assert.NoDirExists(t, out())
		})

		t.Run("a tj-out that cannot be written is an error, with or without its ignore file", func(t *testing.T) {
			RunSetup(t)
			write(t, worktree(), "f", "x")
			require.NoError(t, os.MkdirAll(out(), 0o755))
			lock(t, out(), 0o555)

			// No ignore file yet: creating it fails, and nothing else was made.
			assertDenied(t, errOf(extractOutputs(context.Background(), io.Discard, worktree(), project(), "t", []string{"f"}, nil)), ".gitignore")
			assert.NoFileExists(t, filepath.Join(out(), ".gitignore"))

			// With the ignore file there, it is the staging directory that cannot be made.
			require.NoError(t, os.Chmod(out(), 0o755))
			write(t, out(), ".gitignore", "*\n")
			require.NoError(t, os.Chmod(out(), 0o555))
			assertDenied(t, errOf(extractOutputs(context.Background(), io.Discard, worktree(), project(), "t", []string{"f"}, nil)), filepath.Base(stagingDir(project()))) // the directory of the staging directories
			got, err := os.ReadFile(filepath.Join(out(), ".gitignore"))
			require.NoError(t, err)
			assert.Equal(t, "*\n", string(got))
			assert.NoDirExists(t, stagingDir(project()), "no staging directory")
			assert.Empty(t, outputDirs(t, project()))
		})

		t.Run("an output with something that cannot be read is an error", func(t *testing.T) {
			RunSetup(t)
			write(t, worktree(), "d/ok", "ok")
			write(t, worktree(), "d/locked/x", "x")
			lock(t, filepath.Join(worktree(), "d", "locked"), 0)

			assertDenied(t, errOf(extractOutputs(context.Background(), io.Discard, worktree(), project(), "t", []string{"d"}, nil)), "locked")
			assert.NoDirExists(t, filepath.Join(out(), "t"))
		})

		t.Run("an output that cannot be looked at is an error naming it", func(t *testing.T) {
			RunSetup(t)
			write(t, worktree(), "locked/x", "x")
			lock(t, filepath.Join(worktree(), "locked"), 0)

			_, err := extractOutputs(context.Background(), io.Discard, worktree(), project(), "t", []string{"locked/x"}, nil)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "output locked/x")
		})

		t.Run("old outputs that cannot be removed are an error and stay", func(t *testing.T) {
			RunSetup(t)
			write(t, worktree(), "f", "new")
			write(t, out(), "t/ro/old", "old")
			lock(t, filepath.Join(out(), "t", "ro"), 0o555)

			_, err := extractOutputs(context.Background(), io.Discard, worktree(), project(), "t", []string{"f"}, nil)

			assertDenied(t, err, "ro")
			assert.FileExists(t, filepath.Join(out(), "t", "ro", "old"))
			assert.Equal(t, []string{"t"}, outputDirs(t, project()))
			assert.Empty(t, stagingLeftovers(t, project()), "the staging directory and the lock file were cleaned up")
		})

		t.Run("two outputs that give the same file are an error, as a safety net behind the config check", func(t *testing.T) {
			RunSetup(t)
			write(t, worktree(), "dist/all.txt", "x")

			_, err := extractOutputs(context.Background(), io.Discard, worktree(), project(), "t", []string{"dist", "dist/all.txt"}, nil)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "dist/all.txt is given twice")
			assert.NoDirExists(t, filepath.Join(out(), "t"))
		})

		t.Run("a failure to move the staging directory is an error", func(t *testing.T) {
			RunSetup(t)
			write(t, worktree(), "f", "x")
			renameErrHook.WithError(errors.New("boom")).SetupInTest(t)

			_, err := extractOutputs(context.Background(), io.Discard, worktree(), project(), "t", []string{"f"}, nil)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "boom")
		})

		t.Run("a staging directory that a killed writer left is removed when the lock is taken", func(t *testing.T) {
			RunSetup(t)
			write(t, worktree(), "f", "new")
			write(t, stagingOf(lockFile("t")), "junk", "left by a killed writer")
			makeLockFile(t, "t") // its lock file, which nobody holds

			m, err := extractOutputs(context.Background(), io.Discard, worktree(), project(), "t", []string{"f"}, nil)

			require.NoError(t, err)
			assert.Len(t, m.Entries, 1)
			assert.Equal(t, []string{"f"}, dirNames(t, filepath.Join(out(), "t")))
			assert.Empty(t, stagingLeftovers(t, project()))
		})

		t.Run("a staging directory that cannot be removed is an error, and the old outputs stay", func(t *testing.T) {
			RunSetup(t)
			write(t, worktree(), "f", "new")
			write(t, out(), "t/old", "old")
			write(t, stagingOf(lockFile("t")), "ro/x", "x")
			lock(t, filepath.Join(stagingOf(lockFile("t")), "ro"), 0o555)

			_, err := extractOutputs(context.Background(), io.Discard, worktree(), project(), "t", []string{"f"}, nil)

			assertDenied(t, err, "ro")
			assert.FileExists(t, filepath.Join(out(), "t", "old"))
		})

		t.Run("a staging directory that cannot be made is an error", func(t *testing.T) {
			RunSetup(t)
			write(t, worktree(), "f", "x")
			stagingMkdirErrHook.WithError(errors.New("boom")).SetupInTest(t)

			_, err := extractOutputs(context.Background(), io.Discard, worktree(), project(), "t", []string{"f"}, nil)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "boom")
			assert.NoFileExists(t, lockFile("t"), "the lock file is gone")
		})

		t.Run("a context that is done stops the work, and the old outputs stay", func(t *testing.T) {
			RunSetup(t)
			write(t, worktree(), "f", "new")
			write(t, out(), "t/old", "old")
			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			_, err := extractOutputs(ctx, io.Discard, worktree(), project(), "t", []string{"f"}, nil)

			require.ErrorIs(t, err, context.Canceled)
			assert.FileExists(t, filepath.Join(out(), "t", "old"))
			assert.NoFileExists(t, filepath.Join(out(), "t", "f"))
			assert.Empty(t, stagingLeftovers(t, project()))
		})

		t.Run("a context that is done once the outputs are collected stops before they replace the old ones", func(t *testing.T) {
			RunSetup(t)
			write(t, worktree(), "f", "new")
			write(t, out(), "t/old", "old")
			ctx, cancel := context.WithCancel(context.Background())
			keep := func(string, manifest.Manifest) error { cancel(); return nil }

			_, err := extractOutputs(ctx, io.Discard, worktree(), project(), "t", []string{"f"}, keep)

			require.ErrorIs(t, err, context.Canceled)
			assert.FileExists(t, filepath.Join(out(), "t", "old"))
			assert.NoFileExists(t, filepath.Join(out(), "t", "f"))
			assert.Empty(t, stagingLeftovers(t, project()))
		})

		t.Run("a writer of the same target takes the lock first: the next one waits, and gives up when its context is done", func(t *testing.T) {
			RunSetup(t)
			write(t, worktree(), "f", "new")
			write(t, out(), "t/old", "old")
			inside, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			letGo := func() { once.Do(func() { close(release) }) }
			t.Cleanup(letGo)
			held := make(chan error, 1)
			go func() {
				held <- tmputil.WriteNamed(context.Background(), stagingDir(project()), "t", time.Millisecond, nil, func(io.Writer) error {
					close(inside)
					<-release
					return nil
				}, func(string) error { return nil })
			}()
			<-inside
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()

			var stderr bytes.Buffer

			_, err := extractOutputs(ctx, &stderr, worktree(), project(), "t", []string{"f"}, nil)

			require.ErrorIs(t, err, context.DeadlineExceeded)
			assert.Equal(t, "tj: target t: waiting for another tj to finish writing its outputs\n", stderr.String(), "said once")
			assert.FileExists(t, filepath.Join(out(), "t", "old"))
			letGo()
			require.NoError(t, <-held)
		})
	})

	t.Run("cleanStaging", func(t *testing.T) {
		var stderr bytes.Buffer
		AddSetup(t, func(t *testing.T) { stderr.Reset() })
		later := func() time.Time { return time.Now().Add(time.Hour) } // the files made here are old enough

		t.Run("removes the staging directories and the lock files that nobody holds, and keeps those of a writer that is alive", func(t *testing.T) {
			RunSetup(t)
			makeLockFile(t, "dead")
			write(t, stagingOf(lockFile("dead")), "x", "x")
			write(t, stagingOf(lockFile("live")), "y", "y")
			inside, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			letGo := func() { once.Do(func() { close(release) }) }
			t.Cleanup(letGo)
			held := make(chan error, 1)
			go func() {
				held <- tmputil.WriteNamed(context.Background(), stagingDir(project()), "live", time.Millisecond, nil, func(io.Writer) error {
					close(inside)
					<-release
					return nil
				}, func(string) error { return nil })
			}()
			<-inside

			cleanStaging(project(), &stderr, later())

			assert.ElementsMatch(t, []string{"live", filepath.Base(stagingOf(lockFile("live")))}, stagingLeftovers(t, project()))
			assert.Empty(t, stderr.String())
			letGo()
			require.NoError(t, <-held)
		})

		t.Run("says nothing when there is no directory of staging directories", func(t *testing.T) {
			RunSetup(t)

			cleanStaging(project(), &stderr, later())

			assert.Empty(t, stderr.String())
		})

		t.Run("says on stderr what it could not clean up, and goes on", func(t *testing.T) {
			RunSetup(t)
			makeLockFile(t, "dead")
			removeDeadErrHook.WithError(errors.New("disk trouble")).SetupInTest(t)

			cleanStaging(project(), &stderr, later())

			assert.Contains(t, stderr.String(), "tj: cannot clean up "+stagingDir(project())+": disk trouble")
		})
	})
}
