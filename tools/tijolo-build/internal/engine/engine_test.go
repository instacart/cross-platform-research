//go:build !notest

package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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

func TestRun(t *testing.T) {
	dir := Let(t, func(t *testing.T) string { return t.TempDir() })
	tempDir := Let(t, func(t *testing.T) string { return t.TempDir() })
	var stdout, stderr bytes.Buffer
	var args []string
	var env map[string]string
	AddSetup(t, func(t *testing.T) {
		stdout.Reset()
		stderr.Reset()
		env = map[string]string{"PATH": "/usr/bin:/bin"}
		args = nil
	})
	// userRuns is where the runs are made: <temp>/tj-<uid>/runs.
	userRuns := func() string { return filepath.Join(tempDir(), "tj-"+strconv.Itoa(os.Getuid()), "runs") }
	// onlyRun is the one run in the user directory: its directory and its marker.
	onlyRun := func(t *testing.T) (dir, marker string) {
		t.Helper()
		entries, err := os.ReadDir(userRuns())
		require.NoError(t, err)
		require.Len(t, entries, 2, "a directory and its marker")
		for _, e := range entries {
			if e.IsDir() {
				dir = filepath.Join(userRuns(), e.Name())
			} else {
				marker = filepath.Join(userRuns(), e.Name())
			}
		}
		require.Equal(t, dir+markerSuffix, marker)
		return dir, marker
	}
	// needDeadProcesses skips the test on a system that cannot tell that a process has
	// ended (pidAlive says every process is alive there).
	needDeadProcesses := func(t *testing.T) {
		t.Helper()
		ended := exec.Command("true")
		require.NoError(t, ended.Run())
		if pidAlive(ended.Process.Pid) {
			t.Skip("this system cannot tell that a process has ended")
		}
	}
	// makeLeftover makes the run of a process that is gone (a marker and a directory with an action).
	makeLeftover := func(t *testing.T) string {
		t.Helper()
		dead := exec.Command("true")
		require.NoError(t, dead.Run())
		leftover := filepath.Join(userRuns(), "leftover")
		require.NoError(t, os.MkdirAll(filepath.Join(leftover, "1", "worktree"), 0o700))
		require.NoError(t, os.WriteFile(leftover+markerSuffix, []byte(`{"format": "run/v1", "pid": `+strconv.Itoa(dead.Process.Pid)+`, "keep": false, "host": "`+thisHost()+`", "started": "2026-12-01T00:00:00Z"}`), 0o600))
		return leftover
	}
	run := func() Result {
		return Run(context.Background(), withCache(Options{Dir: dir(), Args: args, TempDir: tempDir(), Env: env, Stdout: &stdout, Stderr: &stderr}))
	}
	write := func(t *testing.T, name, content string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir(), name), []byte(content), 0o644))
	}
	read := func(t *testing.T, name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir(), name))
		require.NoError(t, err)
		return string(data)
	}

	t.Run("runs the targets in the order of the file", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", `targets:
  - {name: zebra, kind: exec, command: "echo zebra"}
  - {name: apple, kind: exec, command: "echo apple"}
`)

		require.Equal(t, 0, run().ExitCode, "stderr: %q", stderr.String())
		assert.Equal(t, "zebra | zebra\napple | apple\n", stdout.String())
	})

	t.Run("a target runs after the targets whose outputs it uses, and gets them", func(t *testing.T) {
		RunSetup(t)
		write(t, "words.txt", "hello\n")
		write(t, "tijolo-build.yml", `targets:
  - {name: count, kind: exec, inputs: [":upper"], command: "wc -c < upper.txt > count.txt", outputs: [count.txt]}
  - {name: upper, kind: exec, inputs: [words.txt], command: "tr a-z A-Z < words.txt > upper.txt", outputs: [upper.txt]}
`)

		require.Equal(t, 0, run().ExitCode, "stderr: %q", stderr.String())
		assert.Equal(t, "HELLO\n", read(t, "tj-out/upper/upper.txt"))
		assert.Equal(t, "6\n", read(t, "tj-out/count/count.txt"))
	})

	t.Run("a target gets the outputs of the targets it uses from the run, not from tj-out", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", `targets:
  - {name: gen, kind: exec, command: "echo made > x", outputs: [x]}
  - {name: tamper, kind: exec, inputs: [":gen"], command: "echo tampered > `+dir()+`/tj-out/gen/x; touch done", outputs: [done]}
  - {name: user, kind: exec, inputs: [":gen"], command: "cat x > y", outputs: [y]}
`)

		require.Equal(t, 0, run().ExitCode, "stderr: %q", stderr.String())
		assert.Equal(t, "tampered\n", read(t, "tj-out/gen/x"), "the command did change the copy in tj-out")
		assert.Equal(t, "made\n", read(t, "tj-out/user/y"), "and the target that uses gen did not see it")
	})

	t.Run("a failing target stops the run, so the targets that use it do not run", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", `targets:
  - {name: gen, kind: exec, command: "exit 2", outputs: [o]}
  - {name: user, kind: exec, inputs: [":gen"], command: "echo ran > ran", outputs: [ran]}
`)

		res := run()

		assert.Equal(t, 1, res.ExitCode)
		assert.Equal(t, 1, res.Ran, "the failed target ran its command, the one after it did not")
		assert.Equal(t, 0, res.Restored)
		assert.Contains(t, stderr.String(), "target gen failed: exit status 2")
		assert.NoDirExists(t, filepath.Join(dir(), "tj-out", "user"))
	})

	t.Run("target names on the command line select targets and what they use", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", `targets:
  - {name: one, kind: exec, command: "echo one >&2; echo 1 > o", outputs: [o]}
  - {name: two, kind: exec, inputs: [":one"], command: "echo two >&2; echo 2 > o2", outputs: [o2]}
  - {name: other, kind: exec, command: "echo other >&2; echo x > o3", outputs: [o3]}
`)
		args = []string{"build", ":two"}

		require.Equal(t, 0, run().ExitCode, "stderr: %q", stderr.String())
		assert.Equal(t, "one | one\ntwo | two\n", stderr.String())
		assert.NoDirExists(t, filepath.Join(dir(), "tj-out", "other"))
	})

	t.Run("resolve prints the key of the outputs alone on standard output, and the commands' output on standard error", func(t *testing.T) {
		RunSetup(t)
		write(t, "a", "hello")
		write(t, "tijolo-build.yml", `targets:
  - {name: dep, kind: exec, command: "echo dep-ran; echo 1 > d", outputs: [d]}
  - {name: copy, kind: exec, inputs: [a, ":dep"], command: "echo copy-ran; cp a b", outputs: [b]}
  - {name: unused, kind: exec, command: "echo unused-ran >&2; echo x > u", outputs: [u]}
`)
		args = []string{"resolve", ":copy"}

		require.Equal(t, 0, run().ExitCode, "stderr: %q", stderr.String())

		assert.Regexp(t, `^d:040000:[0-9a-f]{64}\n$`, stdout.String(), "only the key")
		assert.Contains(t, stderr.String(), "dep | dep-ran")
		assert.Contains(t, stderr.String(), "copy | copy-ran")
		assert.NotContains(t, stderr.String(), "unused-ran", "only the target and what it uses run")
		assert.Equal(t, "hello", read(t, "tj-out/copy/b"))
	})

	t.Run("resolve of :target:/path prints the key of that file, and fails for a path that is not a file of the outputs", func(t *testing.T) {
		for _, tc := range []struct {
			arg, want, failure string
		}{
			{arg: ":app:/d/f", want: "d:100644:2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824\n"},
			{arg: ":app:/d/sub/g", want: "d:100644:2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824\n"},
			{arg: ":app:/d/missing", failure: "d/missing is not in the outputs of :app"},
			{arg: ":app:/d", failure: "d is a directory in the outputs of :app, not a file"},
			{arg: ":app:/d/s", failure: "d/s is not in the outputs of :app"}, // a prefix of a name is not a directory
		} {
			t.Run(tc.arg, func(t *testing.T) {
				RunSetup(t)
				write(t, "a", "hello")
				write(t, "tijolo-build.yml", `targets:
  - {name: app, kind: exec, inputs: [a], command: "mkdir -p d/sub && cp a d/f && cp a d/sub/g", outputs: [d]}
`)
				args = []string{"resolve", tc.arg}

				res := run()

				if tc.failure == "" {
					assert.Equal(t, 0, res.ExitCode)
					assert.Equal(t, tc.want, stdout.String())
					return
				}
				assert.Equal(t, 1, res.ExitCode)
				assert.Empty(t, stdout.String())
				assert.Contains(t, stderr.String(), tc.failure)
			})
		}
	})

	t.Run("printResolved reports a manifest that has no key", func(t *testing.T) {
		var out bytes.Buffer
		bad := manifest.Manifest{Entries: map[string]key.Key{`a\\b`: {Domain: key.Det, Mode: key.File}}}

		err := printResolved(&out, "t", "", bad)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "target t: cannot make the key of its outputs")
		assert.Empty(t, out.String())
	})

	t.Run("with a cache directory the outputs of a target are kept in the store", func(t *testing.T) {
		RunSetup(t)
		write(t, "a", "hello")
		write(t, "tijolo-build.yml", `targets:
  - {name: app, kind: exec, inputs: [a], command: "mkdir d && cp a d/f && cp a g && chmod +x g", outputs: [d, g]}
  - {name: none, kind: exec, command: "true"}
`)
		cacheDir := filepath.Join(t.TempDir(), "cache")
		hello := fileKey("hello")
		exec := hello
		exec.Mode = key.Exec
		runWithCache := func() Result {
			return Run(context.Background(), Options{Dir: dir(), Args: args, TempDir: tempDir(), CacheDir: cacheDir, Env: env, Stdout: &stdout, Stderr: &stderr})
		}

		require.Equal(t, 0, runWithCache().ExitCode, "stderr: %q", stderr.String())

		s := store.NewFiles(filepath.Join(cacheDir, "store"))
		for _, k := range []key.Key{hello, exec} {
			has, err := s.Has(k)
			require.NoError(t, err)
			assert.True(t, has, k.String())
		}
		for name, entries := range map[string]map[string]key.Key{
			"app":  {"d/f": hello, "g": exec},
			"none": {},
		} {
			mk, err := manifest.Manifest{Entries: entries}.Key()
			require.NoError(t, err)
			has, err := s.Has(mk)
			require.NoError(t, err)
			assert.True(t, has, "the manifest of "+name)
		}
	})

	t.Run("the result counts the targets that ran their command and those that the cache answered", func(t *testing.T) {
		RunSetup(t)
		write(t, "a", "hello")
		write(t, "tijolo-build.yml", `targets:
  - {name: one, kind: exec, inputs: [a], command: "cp a o1", outputs: [o1]}
  - {name: two, kind: exec, inputs: [":one"], command: "cp o1 o2", outputs: [o2]}
`)
		cacheDir := filepath.Join(t.TempDir(), "cache")
		runBuild := func(extra ...string) Result {
			return Run(context.Background(), Options{Dir: dir(), Args: append([]string{"build"}, extra...), TempDir: tempDir(), CacheDir: cacheDir, Env: env, Stdout: &stdout, Stderr: &stderr})
		}

		cold := runBuild()
		warm := runBuild()
		noCache := runBuild("--no-cache")

		assert.Equal(t, Result{Ran: 2}, cold)
		assert.Equal(t, Result{Restored: 2}, warm)
		assert.Equal(t, Result{Ran: 2}, noCache, "--no-cache runs every target")
		write(t, "a", "changed")
		assert.Equal(t, Result{Ran: 2}, runBuild(), "a changed input is a miss for the target that reads it, and then for the one that reads its outputs")
	})

	t.Run("--no-cache runs every target, stores the outputs, and neither uses nor records the actions", func(t *testing.T) {
		RunSetup(t)
		write(t, "a", "hello")
		counter := filepath.Join(t.TempDir(), "count")
		write(t, "tijolo-build.yml", "targets:\n  - {name: app, kind: exec, inputs: [a], command: \"echo x >> "+counter+"; cp a b\", outputs: [b]}\n")
		s, actions := fakes(t)
		build := func(extra ...string) Result {
			return Run(context.Background(), Options{Dir: dir(), Args: append([]string{"build"}, extra...), TempDir: tempDir(), DownloadsDir: filepath.Join(tempDir(), "downloads"), Store: s, Actions: actions, Env: env, Stdout: &stdout, Stderr: &stderr})
		}
		runs := func() int {
			data, err := os.ReadFile(counter)
			require.NoError(t, err)
			return strings.Count(string(data), "x\n")
		}

		res := build("--no-cache")

		require.Equal(t, 0, res.ExitCode, stderr.String())
		assert.Equal(t, 1, runs())
		assert.Contains(t, s.Keys(), fileKey("hello"), "the outputs are in the store")
		assert.Empty(t, actions.Actions(), "but no action was recorded")
		got, err := os.ReadFile(filepath.Join(dir(), "tj-out", "app", "b"))
		require.NoError(t, err)
		assert.Equal(t, "hello", string(got), "the outputs are still in tj-out")

		require.Equal(t, 0, build().ExitCode, stderr.String())
		require.Equal(t, 0, build().ExitCode, stderr.String())
		assert.Equal(t, 2, runs(), "with the cache, the second build did not run the command")
		recorded := actions.Actions()
		require.Len(t, recorded, 1)
		var a actioncache.ActionKey
		for k := range recorded {
			a = k
		}

		require.Equal(t, 0, build("--no-cache").ExitCode, stderr.String())

		assert.Equal(t, 3, runs(), "it ran although a valid record of the action was there")
		// Make the record say something else, so that writing it again can be seen.
		other := actioncache.Result{Outputs: key.Key{Domain: key.Det, Mode: key.Fileset, Sum: [32]byte{1}}}
		require.NoError(t, actions.Put(a, other))

		require.Equal(t, 0, build("--no-cache").ExitCode, stderr.String())

		assert.Equal(t, 4, runs())
		assert.Equal(t, map[actioncache.ActionKey]actioncache.Result{a: other}, actions.Actions(), "it did not write the record again")
	})

	t.Run("--check-determinism fails for a target whose outputs differ from the record, and records nothing", func(t *testing.T) {
		RunSetup(t)
		write(t, "a", "hello")
		write(t, "tijolo-build.yml", "targets:\n"+
			"  - {name: steady, kind: exec, inputs: [a], command: \"cp a s\", outputs: [s]}\n"+
			"  - {name: moving, kind: exec, inputs: [a], command: \"echo $$ > m\", outputs: [m]}\n")
		s, actions := fakes(t)
		build := func(extra ...string) Result {
			stderr.Reset()
			return Run(context.Background(), Options{Dir: dir(), Args: append([]string{"build"}, extra...), TempDir: tempDir(), DownloadsDir: filepath.Join(tempDir(), "downloads"), Store: s, Actions: actions, Env: env, Stdout: &stdout, Stderr: &stderr})
		}

		require.Equal(t, 0, build("--check-determinism").ExitCode, stderr.String())
		assert.Contains(t, stderr.String(), "tj: target steady: no earlier record of this action: nothing to compare")
		assert.Empty(t, actions.Actions(), "a check does not record")

		require.Equal(t, 0, build().ExitCode, stderr.String())
		recorded := actions.Actions()
		require.Len(t, recorded, 2)

		res := build("--check-determinism")

		assert.Equal(t, 1, res.ExitCode)
		assert.Contains(t, stderr.String(), "tj: target steady: same outputs as the last time this action ran")
		assert.Contains(t, stderr.String(), "target moving is not deterministic")
		assert.Contains(t, stderr.String(), "m: the content or the mode changed")
		assert.Equal(t, recorded, actions.Actions(), "and the records are the ones the earlier build made")
	})

	t.Run("a run without a cache fails before anything runs", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", "targets:\n  - {name: app, kind: exec, command: \"touch ran\", outputs: [ran]}\n")

		res := Run(context.Background(), Options{Dir: dir(), Args: []string{"build"}, TempDir: tempDir(), Env: env, Stdout: &stdout, Stderr: &stderr})

		assert.Equal(t, 1, res.ExitCode)
		assert.Contains(t, stderr.String(), "a cache is required: give Options.CacheDir, or Options.Store, Options.Actions and Options.DownloadsDir")
		assert.NoFileExists(t, filepath.Join(dir(), "tj-out", "app", "ran"), "nothing ran")
	})

	t.Run("--no-cache and --check-determinism together are a mistake of the command line", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", "targets:\n  - {name: app, kind: exec, command: \"true\"}\n")
		args = []string{"build", "--no-cache", "--check-determinism"}

		res := run()

		assert.Equal(t, 2, res.ExitCode)
		assert.Contains(t, stderr.String(), "--no-cache and --check-determinism cannot be used together")
	})

	t.Run("a cache given as a store and an action cache is used in place of a directory", func(t *testing.T) {
		RunSetup(t)
		write(t, "a", "hello")
		write(t, "tijolo-build.yml", "targets:\n  - {name: app, kind: exec, inputs: [a], command: \"cp a b\", outputs: [b]}\n")
		s, actions := fakes(t)

		res := Run(context.Background(), Options{Dir: dir(), TempDir: tempDir(), DownloadsDir: filepath.Join(tempDir(), "downloads"), Store: s, Actions: actions, Env: env, Stdout: &stdout, Stderr: &stderr})

		require.Equal(t, 0, res.ExitCode, stderr.String())
		assert.Contains(t, s.Keys(), fileKey("hello"))
		assert.Len(t, actions.Actions(), 1)
	})

	t.Run("some of the store, the action cache and the downloads directory, or all with a directory, is a mistake of the caller", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", "targets:\n  - {name: app, kind: exec, command: \"true\"}\n")
		s, actions := fakes(t)
		for name, tc := range map[string]struct {
			o    Options
			want string
		}{
			"a store alone":                   {Options{Store: s}, "Options.Store, Options.Actions and Options.DownloadsDir go together"},
			"an action cache alone":           {Options{Actions: actions}, "Options.Store, Options.Actions and Options.DownloadsDir go together"},
			"a downloads directory alone":     {Options{DownloadsDir: t.TempDir()}, "Options.Store, Options.Actions and Options.DownloadsDir go together"},
			"a store and an action cache":     {Options{Store: s, Actions: actions}, "Options.Store, Options.Actions and Options.DownloadsDir go together"},
			"all three and a cache directory": {Options{Store: s, Actions: actions, DownloadsDir: t.TempDir(), CacheDir: t.TempDir()}, "Options.CacheDir cannot be given with"},
		} {
			t.Run(name, func(t *testing.T) {
				stderr.Reset()
				tc.o.Dir, tc.o.TempDir, tc.o.Env, tc.o.Stdout, tc.o.Stderr = dir(), tempDir(), env, &stdout, &stderr

				res := Run(context.Background(), tc.o)

				assert.Equal(t, 1, res.ExitCode)
				assert.Contains(t, stderr.String(), tc.want)
				assert.NoDirExists(t, filepath.Join(dir(), "tj-out"), "nothing ran")
			})
		}
	})

	t.Run("a build removes the staging directories that killed processes left, and their lock files", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", "targets:\n  - {name: app, kind: exec, command: \"true\"}\n")
		dead := filepath.Join(stagingDir(dir()), "dead")
		require.NoError(t, os.MkdirAll(stagingOf(dead), 0o755))
		require.NoError(t, os.WriteFile(dead, nil, 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(stagingOf(dead), "x"), []byte("x"), 0o644))
		old := time.Now().Add(-time.Hour)
		require.NoError(t, os.Chtimes(dead, old, old))

		res := Run(context.Background(), withCache(Options{Dir: dir(), TempDir: tempDir(), Env: env, Stdout: &stdout, Stderr: &stderr}))

		assert.Equal(t, 0, res.ExitCode, stderr.String())
		assert.NoFileExists(t, dead)
		assert.NoDirExists(t, stagingOf(dead))
	})

	t.Run("a cache directory that cannot be used fails the target that needs it", func(t *testing.T) {
		RunSetup(t)
		write(t, "a", "hello")
		write(t, "tijolo-build.yml", `targets:
  - {name: app, kind: exec, inputs: [a], command: "cp a b", outputs: [b]}
`)
		blocker := filepath.Join(t.TempDir(), "file")
		require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o644))

		res := Run(context.Background(), Options{Dir: dir(), TempDir: tempDir(), CacheDir: filepath.Join(blocker, "cache"), Env: env, Stdout: &stdout, Stderr: &stderr})

		assert.Equal(t, 1, res.ExitCode)
		assert.Contains(t, stderr.String(), "target app: cannot collect its inputs")
		assert.NoFileExists(t, filepath.Join(dir(), "tj-out", "app", "b"), "the command did not run")
	})

	t.Run("resolve of a target that fails prints no key and exits with 1", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", `targets:
  - {name: bad, kind: exec, command: "exit 3", outputs: [o]}
`)
		args = []string{"resolve", ":bad"}

		assert.Equal(t, 1, run().ExitCode)

		assert.Empty(t, stdout.String())
		assert.Contains(t, stderr.String(), "target bad failed: exit status 3")
	})

	t.Run("resolve fails when the key of the outputs cannot be made", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", `targets:
  - {name: odd, kind: exec, command: "mkdir d && echo x > 'd/a\\b'", outputs: [d]}
`)
		args = []string{"resolve", ":odd"}

		assert.Equal(t, 1, run().ExitCode)

		assert.Empty(t, stdout.String())
		assert.Contains(t, stderr.String(), "target odd: cannot collect its outputs")
		assert.Contains(t, stderr.String(), "cannot make the key of the manifest")
	})

	t.Run("list prints the targets in the order they run in and runs nothing", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", `targets:
  - {name: app, kind: exec, inputs: [":lib"], command: "exit 1", outputs: [app]}
  - {name: lib, kind: exec, command: "exit 1", outputs: [lib]}
`)
		args = []string{"list"}

		require.Equal(t, 0, run().ExitCode, "stderr: %q", stderr.String())
		assert.Equal(t, ":lib  exec  outputs lib\n:app  exec  uses :lib  outputs app\n", stdout.String())
		assert.NoDirExists(t, filepath.Join(dir(), "tj-out"))
	})

	t.Run("the run directory is removed when the run ends", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", "targets:\n  - {name: one, kind: exec, command: 'true'}\n")

		require.Equal(t, 0, run().ExitCode, "stderr: %q", stderr.String())

		entries, err := os.ReadDir(userRuns())
		require.NoError(t, err)
		assert.Empty(t, entries, "the directory of the user stays, the run is gone")
		assert.NotContains(t, stderr.String(), "kept")
	})

	t.Run("a run directory that cannot be removed is reported and the run still succeeds", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", "targets:\n  - {name: one, kind: exec, command: 'true'}\n")
		closeDirErrHook.WithError(errors.New("busy")).SetupInTest(t)

		require.Equal(t, 0, run().ExitCode)

		out := stderr.String()
		require.Contains(t, out, "busy")
		require.Contains(t, out, "cannot remove the run directory ")
		assert.Less(t, strings.Index(out, "busy"), strings.Index(out, "cannot remove the run directory "), "the cause comes first, as in every error of tj")
		assert.NotContains(t, stderr.String(), "tj: cannot remove /", "the message does not start with a path that may be gone")
	})

	t.Run("a temporary directory that cannot be used fails the build before any target runs", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", "targets:\n  - {name: one, kind: exec, command: 'echo ran'}\n")
		require.NoError(t, os.Remove(tempDir()))

		assert.Equal(t, 1, run().ExitCode)

		assert.NotContains(t, stdout.String(), "ran")
		assert.Contains(t, stderr.String(), "tj: ")
	})

	t.Run("--keep leaves one directory with a worktree for each action and says how to remove it", func(t *testing.T) {
		RunSetup(t)
		write(t, "in.txt", "hello\n")
		write(t, "tijolo-build.yml", `targets:
  - {name: one, kind: exec, inputs: [in.txt], command: "echo done > made", outputs: [made]}
  - {name: two, kind: exec, inputs: [":one"], command: "cat made"}
`)
		args = []string{"build", "--keep"}

		require.Equal(t, 0, run().ExitCode, "stderr: %q", stderr.String())

		runPath, runMarker := onlyRun(t)
		for _, name := range []string{"1/worktree/in.txt", "1/worktree/made", "2/worktree/made", "1/worktree.json", "2/worktree.json"} {
			assert.FileExists(t, filepath.Join(runPath, filepath.FromSlash(name)))
		}
		assert.Contains(t, stderr.String(), "tj: the worktrees of the actions were kept in "+runPath+"\n")
		assert.FileExists(t, runMarker)
		assert.Contains(t, stderr.String(), "tj: to remove them: rm -rf "+shellQuote(runPath)+" "+shellQuote(runMarker)+"\n")
	})

	t.Run("the printed command is quoted for a shell", func(t *testing.T) {
		RunSetup(t)
		assert.Equal(t, `'/tmp/tj-1/12'`, shellQuote("/tmp/tj-1/12"))
		assert.Equal(t, `'/tmp/it'\''s $HOME `+"`x`"+` é'`, shellQuote("/tmp/it's $HOME `x` é"))
	})

	t.Run("a build removes the runs of processes that died, and list does not", func(t *testing.T) {
		needDeadProcesses(t)
		RunSetup(t)
		write(t, "tijolo-build.yml", "targets:\n  - {name: one, kind: exec, command: 'true'}\n")
		leftover := makeLeftover(t)

		args = []string{"list"}
		require.Equal(t, 0, run().ExitCode)
		assert.DirExists(t, leftover, "list makes no run, so it cleans nothing")

		args = []string{"build"}
		require.Equal(t, 0, run().ExitCode, "stderr: %q", stderr.String())
		assert.NoDirExists(t, leftover)
		assert.NoFileExists(t, leftover+markerSuffix)
		assert.Equal(t, "tj: removed 1 old run(s) of earlier builds\n", stderr.String())
	})

	t.Run("a cancelled build does not stop to clean up", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", "targets:\n  - {name: one, kind: exec, command: 'true'}\n")
		leftover := makeLeftover(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		res := Run(ctx, withCache(Options{Dir: dir(), TempDir: tempDir(), Env: env, Stdout: &stdout, Stderr: &stderr}))

		assert.Equal(t, 1, res.ExitCode)
		assert.DirExists(t, leftover, "the next build, not this one, removes it")
	})

	t.Run("a kept run records that it was kept, and a later build leaves it", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", "targets:\n  - {name: one, kind: exec, command: 'true'}\n")
		args = []string{"build", "--keep"}
		require.Equal(t, 0, run().ExitCode)
		kept, keptMarker := onlyRun(t)
		data, err := os.ReadFile(keptMarker)
		require.NoError(t, err)
		var marker runMarker
		require.NoError(t, json.Unmarshal(data, &marker))
		assert.Equal(t, runMarker{Format: markerFormat, PID: os.Getpid(), Keep: true, Host: thisHost(), Started: marker.Started}, marker)

		// make its process a dead one (a real kept run is always of a process that ended),
		// so that only Keep can be what saves it from the next build
		needDeadProcesses(t)
		ended := exec.Command("true")
		require.NoError(t, ended.Run())
		marker.PID = ended.Process.Pid
		data, err = json.Marshal(marker)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(keptMarker, data, 0o600))

		args = []string{"build"}
		require.Equal(t, 0, run().ExitCode)

		assert.DirExists(t, kept, "a kept run is not removed by the next build, though its process is gone")
		assert.FileExists(t, keptMarker)
	})

	t.Run("--keep also says where the worktrees are when a target fails", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", "targets:\n  - {name: boom, kind: exec, command: 'exit 3'}\n")
		args = []string{"build", "--keep"}

		assert.Equal(t, 1, run().ExitCode)

		assert.Contains(t, stderr.String(), "tj: target boom failed")
		assert.Contains(t, stderr.String(), "were kept in ")
		dir, _ := onlyRun(t)
		assert.DirExists(t, filepath.Join(dir, "1", "worktree"))
	})

	t.Run("an unknown target and a mistake on the command line are exit code 2, with the usage", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", "targets:\n  - {name: one, kind: exec, command: 'true'}\n")

		args = []string{"build", ":nope"}
		assert.Equal(t, 2, run().ExitCode)
		assert.Contains(t, stderr.String(), `tj: no target ":nope"`)
		assert.Contains(t, stderr.String(), "usage: tj")

		stderr.Reset()
		args = []string{"frobnicate"}
		assert.Equal(t, 2, run().ExitCode)
		assert.Contains(t, stderr.String(), `unknown command "frobnicate"`)
	})

	t.Run("help prints the usage on stdout and needs no configuration", func(t *testing.T) {
		RunSetup(t)
		args = []string{"help"}

		assert.Equal(t, 0, run().ExitCode)
		assert.Equal(t, usage, stdout.String())
		assert.Empty(t, stderr.String())
	})

	t.Run("a failing command stops the run and names its target", func(t *testing.T) {
		RunSetup(t)
		write(t, "tijolo-build.yml", `targets:
  - {name: fine, kind: exec, command: "echo fine > fine", outputs: [fine]}
  - {name: boom, kind: exec, command: "echo oops >&2; exit 3"}
  - {name: never, kind: exec, command: "echo never > never", outputs: [never]}
`)

		assert.Equal(t, 1, run().ExitCode)
		assert.Contains(t, stderr.String(), "oops")
		assert.Contains(t, stderr.String(), "tj: target boom failed: exit status 3")
		assert.Equal(t, "fine\n", read(t, "tj-out/fine/fine"))
		assert.NoDirExists(t, filepath.Join(dir(), "tj-out", "never"))
	})

	t.Run("a problem with the configuration is reported and nothing runs", func(t *testing.T) {
		RunSetup(t)

		assert.Equal(t, 1, run().ExitCode)
		assert.Contains(t, stderr.String(), "tj: no tijolo-build.yml in "+dir())
	})
}
