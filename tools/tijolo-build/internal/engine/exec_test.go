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

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/store"
)

// records lists the files of the records of the action cache in cacheDir.
func records(t *testing.T, cacheDir string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(filepath.Join(cacheDir, "actions", "records"), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, path)
		}
		return err
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	require.NoError(t, err)
	return files
}

// inRunDir runs an exec target in a run directory of its own, removed afterwards.
func inRunDir(ctx context.Context, o Options, t Target) error {
	_, err := inRunDirKey(ctx, o, t)
	return err
}

// inRunDirKey is inRunDir, and returns the outputs of the target too.
func inRunDirKey(ctx context.Context, o Options, t Target) (manifest.Manifest, error) {
	return inRunDirWith(ctx, o, t, nil)
}

// inRunDirWith is inRunDirKey, and lets a test change the cache that is opened.
func inRunDirWith(ctx context.Context, o Options, t Target, change func(*cache)) (manifest.Manifest, error) {
	rd, err := newRunDir(o.TempDir, false)
	if err != nil {
		return manifest.Manifest{}, err
	}
	defer func() { _ = rd.close() }()
	rd.cache = openCache(o.CacheDir /* noActions= */, false, o.Stderr, time.Now())
	if change != nil {
		change(rd.cache)
	}
	return runExec(ctx, o, rd, t)
}

func TestExec(t *testing.T) {
	dir := Let(t, func(t *testing.T) string { return t.TempDir() })
	tempDir := Let(t, func(t *testing.T) string { return t.TempDir() })
	var stdout, stderr bytes.Buffer
	var env []string
	AddSetup(t, func(t *testing.T) {
		stdout.Reset()
		stderr.Reset()
		env = []string{"PATH=/usr/bin:/bin"}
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
		cacheDir := filepath.Join(t.TempDir(), "cache")

		m, err := inRunDirKey(context.Background(), Options{Dir: dir(), TempDir: tempDir(), CacheDir: cacheDir, Env: env, Stdout: &stdout, Stderr: &stderr},
			Target{Name: "t", Kind: "exec", Spec: &execSpec{Base: Base{Name: "t", Kind: "exec"}, Inputs: []string{"a"}, Command: "cp a b", Outputs: []string{"b"}}})

		require.NoError(t, err)
		mk, err := m.Key()
		require.NoError(t, err)
		files := records(t, cacheDir)
		require.Len(t, files, 1)
		data, err := os.ReadFile(files[0])
		require.NoError(t, err)
		assert.Contains(t, string(data), `"outputs":"`+mk.String()+`"`)
		has, err := store.NewFiles(filepath.Join(cacheDir, "store")).Has(mk)
		require.NoError(t, err)
		assert.True(t, has, "the manifest the record names is in the store")
	})

	t.Run("the action has another record when its command, an input or the environment changes, and the same one when nothing does", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "a", "hello")
		cacheDir := filepath.Join(t.TempDir(), "cache")
		runWith := func(command string) {
			t.Helper()
			_, err := inRunDirKey(context.Background(), Options{Dir: dir(), TempDir: tempDir(), CacheDir: cacheDir, Env: env, Stdout: &stdout, Stderr: &stderr},
				Target{Name: "t", Kind: "exec", Spec: &execSpec{Base: Base{Name: "t", Kind: "exec"}, Inputs: []string{"a"}, Command: command, Outputs: []string{"b"}}})
			require.NoError(t, err)
		}

		runWith("cp a b")
		runWith("cp a b")
		assert.Len(t, records(t, cacheDir), 1, "the same action")

		runWith("cp a b # changed")
		assert.Len(t, records(t, cacheDir), 2, "another command")

		writeProject(t, "a", "changed")
		runWith("cp a b")
		assert.Len(t, records(t, cacheDir), 3, "another input")

		env = append(env, "EXTRA=1")
		runWith("cp a b")
		assert.Len(t, records(t, cacheDir), 4, "another environment")
	})

	t.Run("a record that cannot be written fails the target", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "a", "hello")
		cacheDir := filepath.Join(t.TempDir(), "cache")
		require.NoError(t, os.MkdirAll(filepath.Join(cacheDir, "actions"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(cacheDir, "actions", "tmp"), []byte("x"), 0o644), "a file where the directory of the temporary files should be")

		err := inRunDir(context.Background(), Options{Dir: dir(), TempDir: tempDir(), CacheDir: cacheDir, Env: env, Stdout: &stdout, Stderr: &stderr},
			Target{Name: "t", Kind: "exec", Spec: &execSpec{Base: Base{Name: "t", Kind: "exec"}, Inputs: []string{"a"}, Command: "cp a b", Outputs: []string{"b"}}})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "target t: cannot record its action")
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
	runCached := func(cacheDir, command string, outputs []string, change ...func(*cache)) (manifest.Manifest, error) {
		var tweak func(*cache)
		if len(change) > 0 {
			tweak = change[0]
		}
		return inRunDirWith(context.Background(), Options{Dir: dir(), TempDir: tempDir(), CacheDir: cacheDir, Env: env, Stdout: &stdout, Stderr: &stderr},
			Target{Name: "t", Kind: "exec", Spec: &execSpec{Base: Base{Name: "t", Kind: "exec"}, Inputs: []string{"a"}, Command: "echo x >> " + count() + "; " + command, Outputs: outputs}}, tweak)
	}
	cached := func(t *testing.T, cacheDir, command string, outputs []string, change ...func(*cache)) manifest.Manifest {
		t.Helper()
		m, err := runCached(cacheDir, command, outputs, change...)
		require.NoError(t, err)
		return m
	}

	t.Run("an action that was answered before does not run again, and its outputs are the same", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "a", "hello")
		cacheDir := filepath.Join(t.TempDir(), "cache")

		first := cached(t, cacheDir, "cp a b; chmod +x b", []string{"b"})
		assert.Equal(t, 1, runCount(t))
		second := cached(t, cacheDir, "cp a b; chmod +x b", []string{"b"})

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
		cacheDir := filepath.Join(t.TempDir(), "cache")
		cached(t, cacheDir, "cp a b", []string{"b"})
		require.NoError(t, os.RemoveAll(filepath.Join(dir(), "tj-out")))

		cached(t, cacheDir, "cp a b", []string{"b"})

		assert.Equal(t, 1, runCount(t), "the command did not run again")
		assert.Equal(t, "hello", output(t, "b"))
	})

	t.Run("a target with no outputs is skipped too, and has no tj-out directory", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "a", "hello")
		cacheDir := filepath.Join(t.TempDir(), "cache")
		cached(t, cacheDir, "true", nil)

		cached(t, cacheDir, "true", nil)

		assert.Equal(t, 1, runCount(t))
		assert.NoDirExists(t, filepath.Join(dir(), "tj-out", "t"))
	})

	t.Run("a changed input or environment runs the command again", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "a", "hello")
		cacheDir := filepath.Join(t.TempDir(), "cache")
		cached(t, cacheDir, "cp a b", []string{"b"})

		writeProject(t, "a", "changed")
		cached(t, cacheDir, "cp a b", []string{"b"})
		assert.Equal(t, 2, runCount(t), "another input")
		assert.Equal(t, "changed", output(t, "b"))

		env = append(env, "EXTRA=1")
		cached(t, cacheDir, "cp a b", []string{"b"})
		assert.Equal(t, 3, runCount(t), "another environment")
	})

	t.Run("a file that is no longer in the store makes the action run again", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "a", "hello")
		cacheDir := filepath.Join(t.TempDir(), "cache")
		cached(t, cacheDir, "cp a b", []string{"b"})
		require.NoError(t, os.RemoveAll(filepath.Join(dir(), "tj-out")))

		cached(t, cacheDir, "cp a b", []string{"b"}, func(c *cache) {
			c.store = flakyStore{Store: c.store, hide: func(k key.Key) bool { return k == plainFile("hello") }}
		})

		assert.Equal(t, 2, runCount(t), "a miss: the command ran")
		assert.Equal(t, "hello", output(t, "b"))
	})

	t.Run("outputs that cannot be restored fail the target and the command does not run", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "a", "hello")
		cacheDir := filepath.Join(t.TempDir(), "cache")
		cached(t, cacheDir, "cp a b", []string{"b"})
		require.NoError(t, os.RemoveAll(filepath.Join(dir(), "tj-out")))
		require.NoError(t, os.WriteFile(filepath.Join(dir(), "tj-out"), []byte("x"), 0o644), "a file where tj-out should be")

		_, err := runCached(cacheDir, "cp a b", []string{"b"})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "target t: cannot restore its outputs")
		assert.Equal(t, 1, runCount(t), "the command did not run again")
	})

	t.Run("a file that goes away between the lookup and the restore makes the action run again", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, "a", "hello")
		cacheDir := filepath.Join(t.TempDir(), "cache")
		cached(t, cacheDir, "cp a b", []string{"b"})

		m := cached(t, cacheDir, "cp a b", []string{"b"}, func(c *cache) {
			c.store = flakyStore{Store: c.store, gone: func(k key.Key) bool { return k == plainFile("hello") }}
		})

		assert.Equal(t, 2, runCount(t), "the command ran")
		assert.Equal(t, plainFile("hello"), m.Entries["b"])
		assert.Equal(t, "hello", output(t, "b"))
	})

	t.Run("a worktree that cannot be keyed fails the target before its command runs, with no cache too", func(t *testing.T) {
		RunSetup(t)
		writeProject(t, `a\b`, "x")

		err := inRunDir(context.Background(), Options{Dir: dir(), TempDir: tempDir(), Env: env, Stdout: &stdout, Stderr: &stderr},
			Target{Name: "t", Kind: "exec", Spec: &execSpec{Base: Base{Name: "t", Kind: "exec"}, Inputs: []string{`a\b`}, Command: "touch ran", Outputs: []string{"ran"}}})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "target t: cannot make the key of its action")
		assert.NoFileExists(t, filepath.Join(dir(), "tj-out", "t", "ran"))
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

	t.Run("the ignore file exists before anything is written under tj-out, also when collecting fails", func(t *testing.T) {
		RunSetup(t)

		require.Error(t, runSpec(&execSpec{Command: "true", Outputs: []string{"missing"}}))

		got, err := os.ReadFile(filepath.Join(dir(), "tj-out", ".gitignore"))
		require.NoError(t, err)
		assert.Equal(t, "*\n", string(got))
		entries, err := os.ReadDir(filepath.Join(dir(), "tj-out"))
		require.NoError(t, err)
		assert.Len(t, entries, 2, "the ignore file and the directory of the staging directories")
		left, err := os.ReadDir(filepath.Join(dir(), "tj-out", ".tmp"))
		require.NoError(t, err)
		assert.Empty(t, left, "no staging directory and no lock file is left")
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
		cancel() // already cancelled: the command is never started

		err := inRunDir(ctx, Options{Dir: dir(), TempDir: tempDir(), Env: env, Stdout: &stdout, Stderr: &stderr},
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
		entries, readErr := os.ReadDir(filepath.Join(dir(), "tj-out"))
		require.NoError(t, readErr)
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		assert.ElementsMatch(t, []string{".gitignore", ".tmp", "t"}, names)
		left, err := os.ReadDir(filepath.Join(dir(), "tj-out", ".tmp"))
		require.NoError(t, err)
		assert.Empty(t, left, "no staging directory and no lock file is left")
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

	t.Run("the command gets only the environment of the options", func(t *testing.T) {
		RunSetup(t)
		env = []string{"PATH=/usr/bin:/bin", "FOO=bar"}
		t.Setenv("FROM_THE_PROCESS", "leaked")

		require.NoError(t, runSpec(&execSpec{Command: "echo $FOO ${FROM_THE_PROCESS-unset} > out", Outputs: []string{"out"}}))

		assert.Equal(t, "bar unset\n", output(t, "out"))
	})

	t.Run("a nil environment is an empty one", func(t *testing.T) {
		RunSetup(t)
		env = nil
		t.Setenv("FROM_THE_PROCESS", "leaked")

		require.NoError(t, runSpec(&execSpec{Command: "echo ${FROM_THE_PROCESS-unset} > out", Outputs: []string{"out"}}))

		assert.Equal(t, "unset\n", output(t, "out"))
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
