//go:build !notest

package engine

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	. "github.com/instacart/go-testsetup/testsetup"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/actioncache"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/store"
)

// inRunDir runs an exec target in a run directory of its own, removed afterwards.
func inRunDir(ctx context.Context, o Options, t Target) error {
	_, err := inRunDirKey(ctx, o, t)
	return err
}

// inRunDirKey is inRunDir, and returns the outputs of the target too. The cache
// is the one the options ask for (Store and Actions, or CacheDir), and one in the
// temporary directory for neither.
func inRunDirKey(ctx context.Context, o Options, t Target) (manifest.Manifest, error) {
	o = withCache(o)
	rd, err := newRunDir(o.TempDir, false)
	if err != nil {
		return manifest.Manifest{}, err
	}
	defer func() { _ = rd.close() }()
	if rd.cache, err = cacheOf(o, useActions, time.Now()); err != nil {
		return manifest.Manifest{}, err
	}
	return runTarget(ctx, o, rd, t)
}

// unwritableActions is an action cache that cannot record anything.
type unwritableActions struct{ actioncache.ActionCache }

func (unwritableActions) Put(actioncache.ActionKey, actioncache.Result) error {
	return errors.New("the records cannot be written")
}

// cancelOnGet is an action cache that cancels a context when it is asked for an
// action, and has no record of it.
type cancelOnGet struct {
	actioncache.ActionCache
	cancel context.CancelFunc
}

func (c cancelOnGet) Get(actioncache.ActionKey) (actioncache.Result, error) {
	c.cancel()
	return actioncache.Result{}, actioncache.ErrNotFound
}

func TestExec(t *testing.T) {
	dir := Let(t, func(t *testing.T) string { return t.TempDir() })
	tempDir := Let(t, func(t *testing.T) string { return t.TempDir() })
	var stdout, stderr bytes.Buffer
	// env is the environment of tj, and listed is the env list of the targets
	// that the cache tests run: EXTRA is the variable they change.
	var listed []string
	var env map[string]string
	AddSetup(t, func(t *testing.T) {
		stdout.Reset()
		stderr.Reset()
		env = map[string]string{"PATH": "/usr/bin:/bin"}
		listed = []string{"EXTRA"}
	})
	runSpec := func(spec *execSpec) error {
		return inRunDir(context.Background(), Options{Dir: dir(), TempDir: tempDir(), Env: env, Stdout: &stdout, Stderr: &stderr},
			Target{Name: "t", Kind: "exec", Spec: spec})
	}
	runExecTarget := func(command string) error { return runSpec(&execSpec{Command: command}) }
	writeProject := func(t *testing.T, name, content string) {
		t.Helper()
		path := filepath.Join(dir(), filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
	// output is a file the target copied to tj-out/t/.
	output := func(t *testing.T, name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir(), "tj-out", "t", filepath.FromSlash(name)))
		require.NoError(t, err)
		return string(data)
	}

	t.Run("with a cache the action is recorded once the outputs are in the store", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "a", "hello")
		s, actions := fakes(t)

		m, err := inRunDirKey(context.Background(), Options{Dir: dir(), TempDir: tempDir(), DownloadsDir: filepath.Join(tempDir(), "downloads"), Store: s, Actions: actions, Env: env, Stdout: &stdout, Stderr: &stderr},
			Target{Name: "t", Kind: "exec", Spec: &execSpec{Base: Base{Name: "t", Kind: "exec"}, Inputs: []string{"a"}, Command: "cp a b", Outputs: []string{"b"}}})

		require.NoError(t, err)
		mk, err := m.Key()
		require.NoError(t, err)
		recorded := actions.Actions()
		require.Len(t, recorded, 1)
		for _, result := range recorded {
			assert.Equal(t, mk, result.Outputs)
		}
		assert.Contains(t, s.Keys(), mk, "the manifest the record names is in the store")
	})

	t.Run("the action has another record when its command, an input or the environment changes, and the same one when nothing does", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "a", "hello")
		s, actions := fakes(t)
		runWith := func(command string) {
			t.Helper()
			_, err := inRunDirKey(context.Background(), Options{Dir: dir(), TempDir: tempDir(), DownloadsDir: filepath.Join(tempDir(), "downloads"), Store: s, Actions: actions, Env: env, Stdout: &stdout, Stderr: &stderr},
				Target{Name: "t", Kind: "exec", Spec: &execSpec{Base: Base{Name: "t", Kind: "exec"}, Inputs: []string{"a"}, Command: command, Outputs: []string{"b"}, Env: listed}})
			require.NoError(t, err)
		}

		runWith("cp a b")
		runWith("cp a b")
		assert.Len(t, actions.Actions(), 1, "the same action")

		runWith("cp a b # changed")
		assert.Len(t, actions.Actions(), 2, "another command")

		writeProject(t, "a", "changed")
		runWith("cp a b")
		assert.Len(t, actions.Actions(), 3, "another input")

		env["EXTRA"] = "1"
		runWith("cp a b")
		assert.Len(t, actions.Actions(), 4, "another environment")
	})

	t.Run("a record that cannot be written fails the target", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "a", "hello")
		s, actions := fakes(t)

		err := inRunDir(context.Background(), Options{Dir: dir(), TempDir: tempDir(), DownloadsDir: filepath.Join(tempDir(), "downloads"), Store: s, Actions: unwritableActions{actions}, Env: env, Stdout: &stdout, Stderr: &stderr},
			Target{Name: "t", Kind: "exec", Spec: &execSpec{Base: Base{Name: "t", Kind: "exec"}, Inputs: []string{"a"}, Command: "cp a b", Outputs: []string{"b"}}})

		require.Error(t, err)
		assert.ErrorContains(t, err, "target t: cannot record its action")
		assert.ErrorContains(t, err, "the records cannot be written")
	})

	// A run of a target with a cache. The command appends "x\n" to a file every
	// time it really runs, and runCount says how many times that was.
	count := func() string { return filepath.Join(tempDir(), "count") }
	runCount := func(t *testing.T) int {
		t.Helper()
		data, err := os.ReadFile(count())
		if errors.Is(err, fs.ErrNotExist) {
			return 0
		}
		require.NoError(t, err)
		parts := strings.Split(string(data), "x\n")
		for _, part := range parts {
			require.Empty(t, part, "the count file holds only lines of x")
		}
		return len(parts) - 1
	}
	runCached := func(s store.Store, actions actioncache.ActionCache, command string, outputs []string) (manifest.Manifest, error) {
		return inRunDirKey(context.Background(), Options{Dir: dir(), TempDir: tempDir(), DownloadsDir: filepath.Join(tempDir(), "downloads"), Store: s, Actions: actions, Env: env, Stdout: &stdout, Stderr: &stderr},
			Target{Name: "t", Kind: "exec", Spec: &execSpec{Base: Base{Name: "t", Kind: "exec"}, Inputs: []string{"a"}, Command: "echo x >> " + count() + "; " + command, Outputs: outputs, Env: listed}})
	}
	cached := func(t *testing.T, s store.Store, actions actioncache.ActionCache, command string, outputs []string) manifest.Manifest {
		t.Helper()
		m, err := runCached(s, actions, command, outputs)
		require.NoError(t, err)
		return m
	}

	t.Run("an action that was answered before does not run again, and its outputs are the same", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "a", "hello")
		s, actions := fakes(t)

		first := cached(t, s, actions, "cp a b; chmod +x b", []string{"b"})
		assert.Equal(t, 1, runCount(t))
		second := cached(t, s, actions, "cp a b; chmod +x b", []string{"b"})

		assert.Equal(t, 1, runCount(t), "the command ran once")
		assert.Equal(t, first, second)
		assert.Equal(t, "hello", output(t, "b"))
		info, err := os.Stat(filepath.Join(dir(), "tj-out", "t", "b"))
		require.NoError(t, err)
		assert.NotZero(t, info.Mode()&0o100, "the executable bit is restored")
	})

	t.Run("the outputs come back from the cache when tj-out was deleted", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "a", "hello")
		s, actions := fakes(t)
		cached(t, s, actions, "cp a b", []string{"b"})
		require.NoError(t, os.RemoveAll(filepath.Join(dir(), "tj-out")))

		cached(t, s, actions, "cp a b", []string{"b"})

		assert.Equal(t, 1, runCount(t), "the command did not run again")
		assert.Equal(t, "hello", output(t, "b"))
	})

	t.Run("a target with no outputs is skipped too, and has no tj-out directory", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "a", "hello")
		s, actions := fakes(t)
		cached(t, s, actions, "true", nil)

		cached(t, s, actions, "true", nil)

		assert.Equal(t, 1, runCount(t))
		assert.NoDirExists(t, filepath.Join(dir(), "tj-out", "t"))
	})

	t.Run("a changed input or environment runs the command again", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "a", "hello")
		s, actions := fakes(t)
		cached(t, s, actions, "cp a b", []string{"b"})

		writeProject(t, "a", "changed")
		cached(t, s, actions, "cp a b", []string{"b"})
		assert.Equal(t, 2, runCount(t), "another input")
		assert.Equal(t, "changed", output(t, "b"))

		env["EXTRA"] = "1"
		cached(t, s, actions, "cp a b", []string{"b"})
		assert.Equal(t, 3, runCount(t), "another environment")
	})

	t.Run("a file that is no longer in the store makes the action run again", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "a", "hello")
		s, actions := fakes(t)
		cached(t, s, actions, "tr a-z A-Z < a > b", []string{"b"})
		require.NoError(t, os.RemoveAll(filepath.Join(dir(), "tj-out")))
		blob, err := s.LocalPath(plainFile("HELLO"))
		require.NoError(t, err)
		require.NoError(t, os.Remove(blob))

		cached(t, s, actions, "tr a-z A-Z < a > b", []string{"b"})

		assert.Equal(t, 2, runCount(t), "a miss: the command ran")
		assert.Equal(t, "HELLO", output(t, "b"))
	})

	t.Run("outputs that cannot be restored fail the target and the command does not run", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "a", "hello")
		s, actions := fakes(t)
		cached(t, s, actions, "cp a b", []string{"b"})
		require.NoError(t, os.RemoveAll(filepath.Join(dir(), "tj-out")))
		require.NoError(t, os.WriteFile(filepath.Join(dir(), "tj-out"), []byte("x"), 0o644), "a file where tj-out should be")

		_, err := runCached(s, actions, "cp a b", []string{"b"})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "target t: cannot restore its outputs")
		assert.Equal(t, 1, runCount(t), "the command did not run again")
	})

	t.Run("a file that goes away between the lookup and the restore makes the action run again", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "a", "hello")
		s, actions := fakes(t)
		cached(t, s, actions, "tr a-z A-Z < a > b", []string{"b"})

		// The file is gone for the restore, which opens it first, and is there for
		// what the run that follows keeps and writes.
		goneOnce := true
		gone := func(k key.Key) bool {
			if k != plainFile("HELLO") || !goneOnce {
				return false
			}
			goneOnce = false
			return true
		}
		m := cached(t, flakyStore{Store: s, gone: gone}, actions, "tr a-z A-Z < a > b", []string{"b"})

		assert.Equal(t, 2, runCount(t), "the command ran")
		assert.Equal(t, plainFile("HELLO"), m.Entries["b"])
		assert.Equal(t, "HELLO", output(t, "b"))
	})

	t.Run("inputs that cannot be keyed fail the target before its command runs", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, `a\b`, "x")

		err := inRunDir(context.Background(), Options{Dir: dir(), TempDir: tempDir(), Env: env, Stdout: &stdout, Stderr: &stderr},
			Target{Name: "t", Kind: "exec", Spec: &execSpec{Base: Base{Name: "t", Kind: "exec"}, Inputs: []string{`a\b`}, Command: "touch ran", Outputs: []string{"ran"}}})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "target t: cannot collect its inputs")
		assert.Contains(t, err.Error(), "cannot make the key of the manifest")
		assert.NoFileExists(t, filepath.Join(dir(), "tj-out", "t", "ran"))
	})

	t.Run("a cache that cannot be looked at fails the target before its command runs", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "a", "hello")
		s, actions := fakes(t)

		_, err := runCached(s, failingActions{actions}, "cp a b", []string{"b"})

		assert.ErrorContains(t, err, "target t: cannot look up its action")
		assert.ErrorContains(t, err, "the records are unreadable")
		assert.Equal(t, 0, runCount(t), "the command did not run")
	})

	t.Run("a worktree that cannot be filled fails the target before its command runs", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "a", "hello")
		s, actions := fakes(t)

		_, err := runCached(flakyStore{Store: s, hide: func(k key.Key) bool { return k == plainFile("hello") }}, actions, "cp a b", []string{"b"})

		require.ErrorIs(t, err, store.ErrNotFound)
		assert.ErrorContains(t, err, "target t: cannot fill its worktree")
		assert.Equal(t, 0, runCount(t), "the command did not run")
	})

	t.Run("the command prints to the engine's streams, each line with the name of the target", func(t *testing.T) {
		RunSetup(t)

		require.NoError(t, runExecTarget("echo out; echo err >&2; printf 'no newline'"))

		assert.Equal(t, "t | out\nt | no newline\n", stdout.String())
		assert.Equal(t, "t | err\n", stderr.String())
	})

	t.Run("a log that cannot be written fails the target with the cause, after the command finished", func(t *testing.T) {
		RunSetup(t)
		o := Options{Dir: dir(), TempDir: tempDir(), Env: env, Stdout: failingWriter{}, Stderr: &stderr}
		// more than a pipe holds: the command would die of a broken pipe if the engine stopped reading
		target := Target{Name: "t", Kind: "exec", Spec: &execSpec{Command: "yes | head -c 300000; echo finished >&2"}}
		err := inRunDir(context.Background(), o, target)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "disk full")
		assert.NotContains(t, err.Error(), "broken pipe")
		assert.Equal(t, "t | finished\n", stderr.String())

		// the last line has no newline, so it is the flush that fails
		target.Spec = &execSpec{Command: "printf partial"}
		err = inRunDir(context.Background(), o, target)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "disk full")
	})

	t.Run("the command runs in a worktree that holds only its inputs", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "a", "A\n")
		writeProject(t, "secret", "S\n")
		writeProject(t, "tijolo-build.yml", "targets: []\n")

		require.NoError(t, runSpec(&execSpec{Command: "echo * > listing; pwd > where", Inputs: []string{"a"}, Outputs: []string{"listing", "where"}}))

		assert.Equal(t, "a\n", output(t, "listing"))
		assert.Contains(t, output(t, "where"), tempDir())
		assert.True(t, strings.HasSuffix(strings.TrimSpace(output(t, "where")), "/worktree"))
		assert.NotContains(t, output(t, "where"), dir())
	})

	t.Run("inputs and outputs can be files in directories, and directories", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "src/one.txt", "one\n")
		writeProject(t, "src/deep/two.txt", "two\n")
		writeProject(t, "other/three.txt", "three\n")

		require.NoError(t, runSpec(&execSpec{
			Command: "mkdir -p out/sub && cat src/one.txt src/deep/two.txt other/three.txt > out/sub/all.txt && cp -r src copy",
			Inputs:  []string{"src", "other/three.txt"},
			Outputs: []string{"out/sub/all.txt", "copy"},
		}))

		assert.Equal(t, "one\ntwo\nthree\n", output(t, "out/sub/all.txt"))
		assert.Equal(t, "two\n", output(t, "copy/deep/two.txt"))
	})

	t.Run("the permissions of the files are kept", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "script", "#!/bin/sh\n")
		require.NoError(t, os.Chmod(filepath.Join(dir(), "script"), 0o755))

		require.NoError(t, runSpec(&execSpec{Command: "cp script tool", Inputs: []string{"script"}, Outputs: []string{"tool"}}))

		info, err := os.Stat(filepath.Join(dir(), "tj-out", "t", "tool"))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o755), info.Mode().Perm())
		info, err = os.Stat(filepath.Join(dir(), "tj-out", "t"))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o755), info.Mode().Perm(), "the output directory is not left private (0700) by the staging directory")
	})

	t.Run("tj-out ignores itself for git, and a file that is already there is left alone", func(t *testing.T) {
		RunSetup(t)
		ignoreFile := filepath.Join(dir(), "tj-out", ".gitignore")

		require.NoError(t, runSpec(&execSpec{Command: "echo x > f", Outputs: []string{"f"}}))
		got, err := os.ReadFile(ignoreFile)
		require.NoError(t, err)
		assert.Equal(t, "*\n", string(got))

		require.NoError(t, os.WriteFile(ignoreFile, []byte("# mine\n"), 0o644))
		require.NoError(t, runSpec(&execSpec{Command: "echo y > f", Outputs: []string{"f"}}))
		got, err = os.ReadFile(ignoreFile)
		require.NoError(t, err)
		assert.Equal(t, "# mine\n", string(got))
	})

	t.Run("a target without outputs, or whose command fails, does not create tj-out", func(t *testing.T) {
		RunSetup(t)

		require.NoError(t, runExecTarget("true"))
		require.Error(t, runSpec(&execSpec{Command: "exit 1", Outputs: []string{"out"}}))

		assert.NoDirExists(t, filepath.Join(dir(), "tj-out"))
	})

	t.Run("nothing is written under tj-out when the outputs cannot be collected", func(t *testing.T) {
		RunSetup(t)

		require.Error(t, runSpec(&execSpec{Command: "true", Outputs: []string{"missing"}}))

		assert.NoDirExists(t, filepath.Join(dir(), "tj-out"))
	})

	t.Run("the ignore file exists before anything is written under tj-out", func(t *testing.T) {
		RunSetup(t)

		require.NoError(t, runSpec(&execSpec{Command: "echo x > f", Outputs: []string{"f"}}))

		got, err := os.ReadFile(filepath.Join(dir(), "tj-out", ".gitignore"))
		require.NoError(t, err)
		assert.Equal(t, "*\n", string(got))
		assert.Equal(t, []string{"t"}, outputDirs(t, dir()))
		assert.Empty(t, stagingLeftovers(t, dir()), "no staging directory and no lock file is left")
	})

	t.Run("a run replaces what an earlier run left in tj-out", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "tj-out/t/stale", "old\n")

		require.NoError(t, runSpec(&execSpec{Command: "echo new > fresh", Outputs: []string{"fresh"}}))

		assert.Equal(t, "new\n", output(t, "fresh"))
		assert.NoFileExists(t, filepath.Join(dir(), "tj-out", "t", "stale"))
	})

	t.Run("an input that does not exist is an error and nothing runs", func(t *testing.T) {
		RunSetup(t)

		err := runSpec(&execSpec{Command: "echo ran", Inputs: []string{"missing"}})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "input missing does not exist in the project")
		assert.Empty(t, stdout.String())
	})

	t.Run("an output that the command did not create is an error", func(t *testing.T) {
		RunSetup(t)

		err := runSpec(&execSpec{Command: "true", Outputs: []string{"nope"}})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "declared output nope was not created")
	})

	t.Run("the worktree is removed afterwards, also when the command fails", func(t *testing.T) {
		RunSetup(t)

		require.NoError(t, runExecTarget("true"))
		require.Error(t, runExecTarget("exit 1"))

		entries, err := os.ReadDir(runsDirOf(t, tempDir()))
		require.NoError(t, err)
		assert.Empty(t, entries)
	})

	t.Run("a worktree with read-only directories is still removed", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("permissions do not apply to root")
		}
		RunSetup(t)

		require.NoError(t, runExecTarget("mkdir -p ro/deep && touch ro/deep/f && chmod 500 ro/deep ro"))

		entries, err := os.ReadDir(runsDirOf(t, tempDir()))
		require.NoError(t, err)
		assert.Empty(t, entries)
		assert.Empty(t, stderr.String(), "nothing to report: the removal worked")
	})

	t.Run("a large file is copied by streaming, with its content intact", func(t *testing.T) {
		RunSetup(t)
		big := bytes.Repeat([]byte("0123456789abcdef"), 1<<16) // 1 MiB
		require.NoError(t, os.WriteFile(filepath.Join(dir(), "big"), big, 0o644))

		require.NoError(t, runSpec(&execSpec{Command: "cp big copy", Inputs: []string{"big"}, Outputs: []string{"copy"}}))

		got, err := os.ReadFile(filepath.Join(dir(), "tj-out", "t", "copy"))
		require.NoError(t, err)
		assert.True(t, bytes.Equal(big, got))
	})

	t.Run("an unknown kind is an error", func(t *testing.T) {
		RunSetup(t)

		_, err := runTarget(context.Background(), Options{Dir: dir(), TempDir: tempDir()}, nil, Target{Name: "t", Kind: "bogus"})

		require.Error(t, err)
		assert.Contains(t, err.Error(), `target t has unknown kind "bogus"`)
	})

	t.Run("a command that cannot be started is an error that says so", func(t *testing.T) {
		RunSetup(t)
		ctx, cancel := context.WithCancel(context.Background())
		s, actions := fakes(t)

		// The context is cancelled when the action is looked up, after the worktree
		// is made: the command is never started.
		err := inRunDir(ctx, Options{Dir: dir(), TempDir: tempDir(), DownloadsDir: filepath.Join(tempDir(), "downloads"), Store: s, Actions: cancelOnGet{actions, cancel}, Env: env, Stdout: &stdout, Stderr: &stderr},
			Target{Name: "t", Kind: "exec", Spec: &execSpec{Command: "true"}})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "target t: cannot run the command")
	})

	t.Run("a worktree that cannot be removed is reported on stderr and the run still succeeds", func(t *testing.T) {
		RunSetup(t)
		removeWorktreeErrHook.WithError(errors.New("busy")).SetupInTest(t)

		require.NoError(t, runExecTarget("true"))

		assert.Contains(t, stderr.String(), "tj: target t: cannot remove its worktree: busy")
	})

	t.Run("the outputs of a failing command are not collected", func(t *testing.T) {
		RunSetup(t)

		require.Error(t, runSpec(&execSpec{Command: "echo x > out; exit 1", Outputs: []string{"out"}}))

		assert.NoFileExists(t, filepath.Join(dir(), "tj-out", "t", "out"))
	})

	t.Run("the temporary directory of an action is private to the user", func(t *testing.T) {
		RunSetup(t)
		rd, err := newRunDir(tempDir(), false)
		require.NoError(t, err)
		worktree, _, err := rd.newWorktree("t")
		require.NoError(t, err)
		defer func() { _ = rd.close() }()

		for _, path := range []string{rd.path, filepath.Dir(worktree)} {
			info, err := os.Stat(path)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o700), info.Mode().Perm(), path)
		}
	})

	t.Run("a failure while collecting the outputs leaves the earlier outputs as they were", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "tj-out/t/old", "old\n")

		err := runSpec(&execSpec{Command: "echo new > one", Outputs: []string{"one", "two"}})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "declared output two was not created")
		assert.Equal(t, "old\n", output(t, "old"))
		assert.NoFileExists(t, filepath.Join(dir(), "tj-out", "t", "one"))
		assert.Equal(t, []string{"t"}, outputDirs(t, dir()))
		assert.Empty(t, stagingLeftovers(t, dir()), "no staging directory and no lock file is left")
	})

	t.Run("symlinks are rejected, also as the declared path itself and on the way to it", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "real/file", "x\n")
		require.NoError(t, os.Symlink("real/file", filepath.Join(dir(), "link")))
		require.NoError(t, os.Symlink("real", filepath.Join(dir(), "dirlink")))

		err := runSpec(&execSpec{Command: "true", Inputs: []string{"link"}})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "link is a symlink")

		err = runSpec(&execSpec{Command: "true", Inputs: []string{"dirlink/file"}})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "dirlink is a symlink")

		err = runSpec(&execSpec{Command: "ln -s /etc/hostname out", Outputs: []string{"out"}})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "out is a symlink")
		assert.NoFileExists(t, filepath.Join(dir(), "tj-out", "t", "out"))
	})

	t.Run("a worktree that cannot be made fails the target and names it", func(t *testing.T) {
		RunSetup(t)
		mkActionDirErrHook.WithError(errors.New("no space")).SetupInTest(t)

		err := runExecTarget("true")

		require.Error(t, err)
		assert.Contains(t, err.Error(), "target t: cannot make its worktree")
		assert.Contains(t, err.Error(), "no space")
	})

	t.Run("a missing temporary directory is an error", func(t *testing.T) {
		RunSetup(t)

		err := inRunDir(context.Background(), Options{Dir: dir(), Env: env, Stdout: &stdout, Stderr: &stderr},
			Target{Name: "t", Kind: "exec", Spec: &execSpec{Command: "true"}})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "Options.TempDir is empty")
	})

	t.Run("the command sees what its env lists and nothing else", func(t *testing.T) {
		RunSetup(t)
		env = map[string]string{"PATH": "/usr/bin:/bin", "FOO": "last", "OTHER": "x"}
		t.Setenv("FROM_THE_PROCESS", "leaked")

		require.NoError(t, runSpec(&execSpec{
			Command: "echo $FOO ${OTHER-unset} ${NOT_IN_TJ-unset} $SET ${FROM_THE_PROCESS-unset} ${PATH+path} > out",
			Outputs: []string{"out"},
			Env:     []string{"FOO", "NOT_IN_TJ", "SET=set=1"},
		}))

		assert.Equal(t, "last unset unset set=1 unset path\n", output(t, "out"))
	})

	t.Run("a command with no env list sees an empty environment", func(t *testing.T) {
		RunSetup(t)
		t.Setenv("FROM_THE_PROCESS", "leaked")

		require.NoError(t, runSpec(&execSpec{Command: "echo ${FROM_THE_PROCESS-unset} > out", Outputs: []string{"out"}}))

		assert.Equal(t, "unset\n", output(t, "out"))
	})

	t.Run("the environment of tj does not change the key of the variables not listed", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "a", "hello")
		s, actions := fakes(t)
		cached(t, s, actions, "cp a b", []string{"b"})

		env["NOT_LISTED"] = "1"
		cached(t, s, actions, "cp a b", []string{"b"})

		assert.Equal(t, 1, runCount(t))
	})

	t.Run("a cancelled run does not wait for a command that keeps the streams open", func(t *testing.T) {
		RunSetup(t)
		waitDelayHook.WithValue(100 * time.Millisecond).SetupInTest(t)
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		start := time.Now()

		err := inRunDir(ctx, Options{Dir: dir(), TempDir: tempDir(), Env: env, Stdout: &stdout, Stderr: &stderr},
			Target{Name: "t", Kind: "exec", Spec: &execSpec{Command: "sleep 30; echo late"}})

		require.Error(t, err)
		assert.Less(t, time.Since(start), 10*time.Second)
	})

	t.Run("a failing command is an error that names the target and keeps the exit code reachable", func(t *testing.T) {
		RunSetup(t)

		err := runExecTarget("exit 3")

		require.Error(t, err)
		assert.Equal(t, "target t failed: exit status 3", err.Error())
		var exitErr *exec.ExitError
		require.True(t, errors.As(err, &exitErr))
		assert.Equal(t, 3, exitErr.ExitCode())
	})
}
