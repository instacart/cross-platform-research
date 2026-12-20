//go:build !notest

package casetest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/instacart/go-testhooks/testhooks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	. "github.com/instacart/go-testsetup/testsetup"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/engine"
)

// errInjector is what the test hooks for errors offer: the hook types of
// go-testhooks are not exported, so the tests name them by this interface.
type errInjector interface {
	WithError(fakeErr error) testhooks.WithSetup
}

// recorder is a T that remembers what the harness reported instead of
// failing the test that drives it.
type recorder struct {
	t      *testing.T
	errors []string
}

func (r *recorder) Helper() {}

func (r *recorder) Errorf(format string, args ...any) {
	r.errors = append(r.errors, fmt.Sprintf(format, args...))
}

func (r *recorder) TempDir() string { return r.t.TempDir() }

func (r *recorder) all() string { return strings.Join(r.errors, "\n") }

// writeTree creates the files under dir. The keys are slash-separated paths
// (the form used everywhere inside tijolo), converted to the host separator
// only here, where the filesystem is touched.
func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
		require.NoError(t, os.Chmod(path, 0o644)) // not subject to the umask
	}
}

// outputsMatching returns the content of a case.yml that lists these paths.
func outputsMatching(paths ...string) string {
	return "outputs_matching:\n  - " + strings.Join(paths, "\n  - ") + "\n"
}

// writeCase writes a case: its input/ and output/ trees and a case.yml that
// lists every file of output.
func writeCase(t *testing.T, dir string, input, output map[string]string) {
	t.Helper()
	paths := make([]string, 0, len(output))
	for p := range output {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	writeTree(t, filepath.Join(dir, "input"), input)
	writeTree(t, filepath.Join(dir, "output"), output)
	writeTree(t, dir, map[string]string{"case.yml": outputsMatching(paths...)})
}

// engineCopyAToB is a fake engine that does what the real placeholder does.
func engineCopyAToB(_ context.Context, o engine.Options) engine.Result {
	data, err := os.ReadFile(filepath.Join(o.Dir, "a"))
	if err != nil {
		fmt.Fprintln(o.Stderr, err)
		return engine.Result{ExitCode: 1}
	}
	if err := os.WriteFile(filepath.Join(o.Dir, "b"), data, 0o644); err != nil {
		fmt.Fprintln(o.Stderr, err)
		return engine.Result{ExitCode: 1}
	}
	return engine.Result{}
}

func TestCasetest(t *testing.T) {
	t.Run("RunCase", func(t *testing.T) {
		caseDir := Let(t, func(t *testing.T) string { return t.TempDir() })
		rec := Let(t, func(t *testing.T) *recorder { return &recorder{t: t} })
		var input, output map[string]string
		AddSetup(t, func(t *testing.T) {
			input = map[string]string{"a": "hello\n"}
			output = map[string]string{"b": "hello\n"}
		})
		// run builds the case from input and output and runs the harness on it.
		run := func(t *testing.T, engineFn RunFunc) {
			t.Helper()
			writeCase(t, caseDir(), input, output)
			RunCase(rec(), caseDir(), engineFn)
		}

		t.Run("passes when the engine produces the expected files", func(t *testing.T) {
			RunSetup(t)
			run(t, engineCopyAToB)
			assert.Empty(t, rec().errors)
		})

		t.Run("expected files in subdirectories are found", func(t *testing.T) {
			RunSetup(t)
			input = map[string]string{"dir/a": "x"}
			output = map[string]string{"dir/sub/b": "x"}
			run(t, func(_ context.Context, o engine.Options) engine.Result {
				require.NoError(t, os.MkdirAll(filepath.Join(o.Dir, filepath.FromSlash("dir/sub")), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(o.Dir, filepath.FromSlash("dir/sub/b")), []byte("x"), 0o644))
				return engine.Result{}
			})
			assert.Empty(t, rec().errors)
		})

		t.Run("the engine runs on a copy and never touches the case", func(t *testing.T) {
			RunSetup(t)
			run(t, engineCopyAToB)
			assert.NoFileExists(t, filepath.Join(caseDir(), "input", "b"))
		})

		t.Run("reports a missing file", func(t *testing.T) {
			RunSetup(t)
			run(t, func(context.Context, engine.Options) engine.Result { return engine.Result{} })
			require.Len(t, rec().errors, 1)
			assert.Equal(t, "missing file b", rec().errors[0])
		})

		t.Run("reports a file with different content", func(t *testing.T) {
			RunSetup(t)
			run(t, func(_ context.Context, o engine.Options) engine.Result {
				require.NoError(t, os.WriteFile(filepath.Join(o.Dir, "b"), []byte("other\n"), 0o644))
				return engine.Result{}
			})
			require.Len(t, rec().errors, 1)
			assert.Contains(t, rec().errors[0], "file b differs")
			assert.Contains(t, rec().errors[0], `want: "hello\n"`)
			assert.Contains(t, rec().errors[0], `got: "other\n"`)
		})

		t.Run("reports a failed run with its output", func(t *testing.T) {
			RunSetup(t)
			run(t, func(_ context.Context, o engine.Options) engine.Result {
				fmt.Fprintln(o.Stdout, "some progress")
				fmt.Fprintln(o.Stderr, "something broke")
				return engine.Result{ExitCode: 3}
			})
			assert.Contains(t, rec().all(), "exited with code 3")
			assert.Contains(t, rec().all(), "some progress")
			assert.Contains(t, rec().all(), "something broke")
		})

		t.Run("reports an input file that the run edited", func(t *testing.T) {
			RunSetup(t)
			input = map[string]string{"a": "hello\n", "dir/c": "keep\n"}
			run(t, func(ctx context.Context, o engine.Options) engine.Result {
				require.NoError(t, os.WriteFile(filepath.Join(o.Dir, "dir", "c"), []byte("changed\n"), 0o644))
				return engineCopyAToB(ctx, o)
			})
			require.Len(t, rec().errors, 1)
			assert.Contains(t, rec().errors[0], "input file dir/c was changed by the run")
			assert.Contains(t, rec().errors[0], `want: "keep\n"`)
			assert.Contains(t, rec().errors[0], `got: "changed\n"`)
		})

		t.Run("reports an input file that the run made unreadable", func(t *testing.T) {
			if os.Geteuid() == 0 {
				t.Skip("permissions do not apply to root")
			}
			RunSetup(t)
			run(t, func(ctx context.Context, o engine.Options) engine.Result {
				res := engineCopyAToB(ctx, o)
				require.NoError(t, os.Chmod(filepath.Join(o.Dir, "a"), 0))
				return res
			})
			assert.Contains(t, rec().all(), "cannot read input file a")
		})

		t.Run("a failure while checking or listing the inputs is reported", func(t *testing.T) {
			hooks := map[string]struct {
				hook errInjector
				want string
			}{
				"walking the inputs to compare them": {checkInputsWalkHook, "cannot check the inputs"},
				"reading an input to compare it":     {readInputErrHook, "cannot check the inputs"},
				"listing the inputs":                 {listInputsWalkHook, "cannot list the inputs"},
				"looking for unexpected files":       {unexpectedFilesWalkHook, "cannot look for unexpected files"},
			}
			for name, tc := range hooks {
				t.Run(name, func(t *testing.T) {
					RunSetup(t)
					tc.hook.WithError(errors.New("io trouble")).SetupInTest(t)

					run(t, engineCopyAToB)

					assert.Contains(t, rec().all(), tc.want)
					assert.Contains(t, rec().all(), "io trouble")
				})
			}
		})

		t.Run("reports an input file that the run deleted", func(t *testing.T) {
			RunSetup(t)
			input = map[string]string{"a": "hello\n", "other": "x\n"}
			run(t, func(ctx context.Context, o engine.Options) engine.Result {
				res := engineCopyAToB(ctx, o)
				require.NoError(t, os.Remove(filepath.Join(o.Dir, "other")))
				return res
			})
			require.Len(t, rec().errors, 1)
			assert.Equal(t, "input file other was deleted by the run", rec().errors[0])
		})

		t.Run("the engine gets a controlled environment with a HOME outside the run directory", func(t *testing.T) {
			RunSetup(t)
			writeCase(t, caseDir(), input, output)
			var gotDir string
			var gotEnv []string
			RunCase(rec(), caseDir(), func(ctx context.Context, o engine.Options) engine.Result {
				gotDir, gotEnv = o.Dir, o.Env
				return engineCopyAToB(ctx, o)
			})
			assert.Empty(t, rec().errors)
			assert.Contains(t, gotEnv, "LC_ALL=C")
			assert.Contains(t, gotEnv, "TZ=UTC")
			var home string
			for _, kv := range gotEnv {
				if v, ok := strings.CutPrefix(kv, "HOME="); ok {
					home = v
				}
			}
			require.NotEmpty(t, home)
			assert.NotEqual(t, gotDir, home)
			assert.NotContains(t, home+"/", gotDir+"/")
			assert.Len(t, gotEnv, 4, "nothing from the machine is inherited")
		})

		t.Run("reports an input file whose mode the run changed", func(t *testing.T) {
			RunSetup(t)
			run(t, func(ctx context.Context, o engine.Options) engine.Result {
				require.NoError(t, os.Chmod(filepath.Join(o.Dir, "a"), 0o755))
				return engineCopyAToB(ctx, o)
			})
			require.Len(t, rec().errors, 1)
			assert.Equal(t, "input file a changed mode from -rw-r--r-- to -rwxr-xr-x during the run", rec().errors[0])
		})

		t.Run("reports an input file that the run replaced by a symlink", func(t *testing.T) {
			RunSetup(t)
			run(t, func(ctx context.Context, o engine.Options) engine.Result {
				res := engineCopyAToB(ctx, o)
				require.NoError(t, os.Remove(filepath.Join(o.Dir, "a")))
				require.NoError(t, os.Symlink("b", filepath.Join(o.Dir, "a")))
				return res
			})
			require.Len(t, rec().errors, 1)
			assert.Equal(t, "input file a was replaced by a symlink (a) during the run", rec().errors[0])
		})

		t.Run("reports a file that is neither an input nor listed", func(t *testing.T) {
			RunSetup(t)
			run(t, func(ctx context.Context, o engine.Options) engine.Result {
				require.NoError(t, os.MkdirAll(filepath.Join(o.Dir, "state", "cache"), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(o.Dir, "state", "cache", "leftover"), []byte("x"), 0o644))
				require.NoError(t, os.Mkdir(filepath.Join(o.Dir, "empty-dir"), 0o755))
				return engineCopyAToB(ctx, o)
			})
			require.Len(t, rec().errors, 1)
			assert.Contains(t, rec().errors[0], "unexpected file state/cache/leftover")
			assert.Contains(t, rec().errors[0], "outputs_matching")
		})

		t.Run("files under an ignored path and ignored files are allowed", func(t *testing.T) {
			RunSetup(t)
			writeCase(t, caseDir(), input, output)
			writeTree(t, caseDir(), map[string]string{"case.yml": outputsMatching("b") + "ignore:\n  - state\n  - log.txt\n"})
			RunCase(rec(), caseDir(), func(ctx context.Context, o engine.Options) engine.Result {
				require.NoError(t, os.MkdirAll(filepath.Join(o.Dir, "state", "cache"), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(o.Dir, "state", "cache", "leftover"), []byte("x"), 0o644))
				require.NoError(t, os.WriteFile(filepath.Join(o.Dir, "log.txt"), []byte("x"), 0o644))
				return engineCopyAToB(ctx, o)
			})
			assert.Empty(t, rec().errors)
		})

		t.Run("an ignored directory is not looked into", func(t *testing.T) {
			if os.Geteuid() == 0 {
				t.Skip("permissions do not apply to root")
			}
			RunSetup(t)
			writeCase(t, caseDir(), input, output)
			writeTree(t, caseDir(), map[string]string{"case.yml": outputsMatching("b") + "ignore:\n  - cache\n"})
			var locked string
			RunCase(rec(), caseDir(), func(ctx context.Context, o engine.Options) engine.Result {
				locked = filepath.Join(o.Dir, "cache", "locked")
				require.NoError(t, os.MkdirAll(locked, 0o755))
				require.NoError(t, os.Chmod(locked, 0))
				return engineCopyAToB(ctx, o)
			})
			t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
			assert.Empty(t, rec().errors)
		})

		t.Run("the tj-out/.gitignore of the engine is always allowed, and can still be listed", func(t *testing.T) {
			RunSetup(t)
			// Not listed or ignored by the case: accepted. A sibling in tj-out is still an unexpected file.
			writeCase(t, caseDir(), input, output)
			RunCase(rec(), caseDir(), func(ctx context.Context, o engine.Options) engine.Result {
				require.NoError(t, os.MkdirAll(filepath.Join(o.Dir, "tj-out"), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(o.Dir, "tj-out", ".gitignore"), []byte("*\n"), 0o644))
				require.NoError(t, os.WriteFile(filepath.Join(o.Dir, "tj-out", "stray"), []byte("x"), 0o644))
				return engineCopyAToB(ctx, o)
			})
			require.Len(t, rec().errors, 1)
			assert.Contains(t, rec().errors[0], "unexpected file tj-out/stray")

			// Listed, its content is checked like any golden file.
			rec().errors = nil
			output = map[string]string{"b": "hello\n", "tj-out/.gitignore": "*\n"}
			writeCase(t, caseDir(), input, output)
			RunCase(rec(), caseDir(), func(ctx context.Context, o engine.Options) engine.Result {
				require.NoError(t, os.MkdirAll(filepath.Join(o.Dir, "tj-out"), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(o.Dir, "tj-out", ".gitignore"), []byte("different\n"), 0o644))
				return engineCopyAToB(ctx, o)
			})
			require.Len(t, rec().errors, 1)
			assert.Contains(t, rec().errors[0], "file tj-out/.gitignore differs")
		})

		t.Run("an ignored directory does not hide a sibling with a similar name", func(t *testing.T) {
			RunSetup(t)
			writeCase(t, caseDir(), input, output)
			writeTree(t, caseDir(), map[string]string{"case.yml": outputsMatching("b") + "ignore:\n  - state\n"})
			RunCase(rec(), caseDir(), func(ctx context.Context, o engine.Options) engine.Result {
				require.NoError(t, os.WriteFile(filepath.Join(o.Dir, "state2"), []byte("x"), 0o644))
				return engineCopyAToB(ctx, o)
			})
			require.Len(t, rec().errors, 1)
			assert.Contains(t, rec().errors[0], "unexpected file state2")
		})

		t.Run("an engine that leaves the inputs alone passes", func(t *testing.T) {
			RunSetup(t)
			input = map[string]string{"a": "hello\n", "dir/c": "keep\n"}
			run(t, engineCopyAToB)
			assert.Empty(t, rec().errors)
		})

		t.Run("the engine gets the args of the case and a failure the case expects passes", func(t *testing.T) {
			RunSetup(t)
			writeTree(t, filepath.Join(caseDir(), "input"), input)
			writeTree(t, caseDir(), map[string]string{"case.yml": "args: [build, ':x']\nexit_code: 3\n"})
			var got []string
			RunCase(rec(), caseDir(), func(_ context.Context, o engine.Options) engine.Result {
				got = o.Args
				return engine.Result{ExitCode: 3}
			})
			assert.Equal(t, []string{"build", ":x"}, got)
			assert.Empty(t, rec().errors)
		})

		t.Run("a case without output/ is fine when it lists no golden file", func(t *testing.T) {
			RunSetup(t)
			writeTree(t, filepath.Join(caseDir(), "input"), input)
			writeTree(t, caseDir(), map[string]string{"case.yml": "exit_code: 1\n"})
			RunCase(rec(), caseDir(), func(context.Context, engine.Options) engine.Result {
				return engine.Result{ExitCode: 1}
			})
			assert.Empty(t, rec().errors)
		})

		t.Run("reports an exit code that is not the expected one", func(t *testing.T) {
			RunSetup(t)
			writeTree(t, filepath.Join(caseDir(), "input"), input)
			writeTree(t, caseDir(), map[string]string{"case.yml": "exit_code: 1\n"})
			RunCase(rec(), caseDir(), func(_ context.Context, o engine.Options) engine.Result {
				fmt.Fprintln(o.Stderr, "it worked")
				return engine.Result{}
			})
			require.Len(t, rec().errors, 1)
			assert.Contains(t, rec().errors[0], "exited with code 0, want 1")
			assert.Contains(t, rec().errors[0], "it worked")
		})

		t.Run("stdout and stderr are checked, with the run directory as $DIR", func(t *testing.T) {
			RunSetup(t)
			writeTree(t, filepath.Join(caseDir(), "input"), input)
			writeTree(t, caseDir(), map[string]string{"case.yml": "stdout:\n  equals: \"done\\n\"\nstderr:\n  contains: [\"at $DIR/a\", \"warning\"]\n"})
			RunCase(rec(), caseDir(), func(_ context.Context, o engine.Options) engine.Result {
				fmt.Fprintln(o.Stdout, "done")
				fmt.Fprintf(o.Stderr, "warning: problem at %s\n", filepath.Join(o.Dir, "a"))
				return engine.Result{}
			})
			assert.Empty(t, rec().errors)
		})

		t.Run("reports a stdout that differs and a stderr that misses a string", func(t *testing.T) {
			RunSetup(t)
			writeTree(t, filepath.Join(caseDir(), "input"), input)
			writeTree(t, caseDir(), map[string]string{"case.yml": "stdout:\n  equals: \"done\\n\"\nstderr:\n  contains: [\"warning\"]\n"})
			RunCase(rec(), caseDir(), func(_ context.Context, o engine.Options) engine.Result {
				fmt.Fprintln(o.Stdout, "almost done")
				fmt.Fprintln(o.Stderr, "all fine")
				return engine.Result{}
			})
			require.Len(t, rec().errors, 2)
			assert.Contains(t, rec().errors[0], "stdout differs")
			assert.Contains(t, rec().errors[0], `want: "done\n"`)
			assert.Contains(t, rec().errors[0], `got: "almost done\n"`)
			assert.Contains(t, rec().errors[1], `stderr does not contain "warning"`)
		})

		t.Run("an empty equals says that nothing must be printed", func(t *testing.T) {
			RunSetup(t)
			writeTree(t, filepath.Join(caseDir(), "input"), input)
			writeTree(t, caseDir(), map[string]string{"case.yml": "stdout:\n  equals: \"\"\n"})
			RunCase(rec(), caseDir(), func(_ context.Context, o engine.Options) engine.Result {
				fmt.Fprintln(o.Stdout, "noise")
				return engine.Result{}
			})
			require.Len(t, rec().errors, 1)
			assert.Contains(t, rec().errors[0], "stdout differs")
		})

		t.Run("a run that must succeed and fails is reported with the expected code 0", func(t *testing.T) {
			RunSetup(t)
			run(t, func(context.Context, engine.Options) engine.Result { return engine.Result{ExitCode: 2} })
			assert.Contains(t, rec().all(), "exited with code 2, want 0")
		})

		t.Run("reports a golden file that case.yml does not list", func(t *testing.T) {
			RunSetup(t)
			output = map[string]string{"b": "hello\n", "extra": "left over\n"}
			writeCase(t, caseDir(), input, output)
			writeTree(t, caseDir(), map[string]string{"case.yml": outputsMatching("b")})
			RunCase(rec(), caseDir(), engineCopyAToB)
			require.Len(t, rec().errors, 1)
			assert.Equal(t, "unused golden file output/extra: it is not listed in case.yml", rec().errors[0])
		})

		t.Run("reports a listed path that has no golden file", func(t *testing.T) {
			RunSetup(t)
			writeCase(t, caseDir(), input, output)
			writeTree(t, caseDir(), map[string]string{"case.yml": outputsMatching("b", "missing")})
			RunCase(rec(), caseDir(), engineCopyAToB)
			require.Len(t, rec().errors, 1)
			assert.Equal(t, "golden file output/missing not found", rec().errors[0])
		})

		t.Run("reports a listed file the engine did not produce", func(t *testing.T) {
			RunSetup(t)
			output = map[string]string{"b": "hello\n", "other": "not checked here\n"}
			writeCase(t, caseDir(), input, output)
			writeTree(t, caseDir(), map[string]string{"case.yml": outputsMatching("b", "other")})
			RunCase(rec(), caseDir(), engineCopyAToB)
			require.Len(t, rec().errors, 1)
			assert.Equal(t, "missing file other", rec().errors[0])
		})

		t.Run("a case without case.yml or with a bad one is reported before the engine runs", func(t *testing.T) {
			for name, ymlContent := range map[string]string{"missing": "", "unknown field": "outputs_matchin:\n  - b\n"} {
				t.Run(name, func(t *testing.T) {
					RunSetup(t)
					ran := false
					fake := func(ctx context.Context, o engine.Options) engine.Result {
						ran = true
						return engineCopyAToB(ctx, o)
					}
					writeTree(t, filepath.Join(caseDir(), "input"), input)
					writeTree(t, filepath.Join(caseDir(), "output"), output)
					if ymlContent != "" {
						writeTree(t, caseDir(), map[string]string{"case.yml": ymlContent})
					}
					RunCase(rec(), caseDir(), fake)
					require.Len(t, rec().errors, 1)
					if ymlContent == "" {
						assert.Contains(t, rec().errors[0], "has no case.yml")
					} else {
						assert.Contains(t, rec().errors[0], "outputs_matchin")
					}
					assert.False(t, ran)
				})
			}
		})

		t.Run("reports a case without output", func(t *testing.T) {
			RunSetup(t)
			writeTree(t, filepath.Join(caseDir(), "input"), input)
			writeTree(t, caseDir(), map[string]string{"case.yml": outputsMatching("b")})
			RunCase(rec(), caseDir(), engineCopyAToB)
			require.Len(t, rec().errors, 1)
			assert.Contains(t, rec().errors[0], "has no output directory")
		})

		t.Run("reports a case without input", func(t *testing.T) {
			RunSetup(t)
			writeTree(t, filepath.Join(caseDir(), "output"), output)
			writeTree(t, caseDir(), map[string]string{"case.yml": outputsMatching("b")})
			RunCase(rec(), caseDir(), engineCopyAToB)
			require.Len(t, rec().errors, 1)
			assert.Contains(t, rec().errors[0], "has no input directory")
		})

		t.Run("reports an expected file that cannot be read and still checks the others", func(t *testing.T) {
			RunSetup(t)
			output = map[string]string{"dir": "x", "b": "hello\n"}
			run(t, func(_ context.Context, o engine.Options) engine.Result {
				// "dir" is a directory instead of a file; b is right.
				require.NoError(t, os.Mkdir(filepath.Join(o.Dir, "dir"), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(o.Dir, "b"), []byte("hello\n"), 0o644))
				return engine.Result{}
			})
			require.Len(t, rec().errors, 1)
			assert.Contains(t, rec().errors[0], "cannot read dir")
		})

		t.Run("reports a parent that is a file instead of a directory", func(t *testing.T) {
			RunSetup(t)
			output = map[string]string{"dir/b": "x"}
			run(t, func(_ context.Context, o engine.Options) engine.Result {
				require.NoError(t, os.WriteFile(filepath.Join(o.Dir, "dir"), []byte("x"), 0o644))
				return engine.Result{}
			})
			assert.Contains(t, rec().all(), "cannot read dir/b")
		})

		t.Run("reports an input that cannot be copied", func(t *testing.T) {
			RunSetup(t)
			writeCase(t, caseDir(), input, output)
			require.NoError(t, os.Symlink("a", filepath.Join(caseDir(), "input", "link")))
			RunCase(rec(), caseDir(), engineCopyAToB)
			require.Len(t, rec().errors, 1)
			assert.Contains(t, rec().errors[0], "cannot prepare the case")
			assert.Contains(t, rec().errors[0], "unsupported file type for link")
		})

		t.Run("a failure while preparing the case is reported with a stack trace", func(t *testing.T) {
			hooks := map[string]errInjector{
				"walking the input":    copyWalkErrHook,
				"reading file info":    copyInfoErrHook,
				"creating a directory": copyMkdirErrHook,
				"reading a file":       copyReadErrHook,
				"writing a file":       copyWriteErrHook,
			}
			for name, hook := range hooks {
				t.Run(name, func(t *testing.T) {
					RunSetup(t)
					// A plain error has no stack: the one shown must come from the harness.
					hook.WithError(errors.New("disk on fire")).SetupInTest(t)
					run(t, engineCopyAToB)
					require.Len(t, rec().errors, 1)
					assert.Contains(t, rec().errors[0], "cannot prepare the case")
					assert.Contains(t, rec().errors[0], "cannot copy "+filepath.Join(caseDir(), "input"))
					assert.Contains(t, rec().errors[0], "disk on fire")
					assert.Contains(t, rec().errors[0], "casetest.go")
				})
			}
		})

		t.Run("an unreadable directory in the input is reported", func(t *testing.T) {
			if os.Geteuid() == 0 {
				t.Skip("permissions do not apply to root")
			}
			RunSetup(t)
			writeCase(t, caseDir(), input, output)
			locked := filepath.Join(caseDir(), "input", "locked")
			require.NoError(t, os.Mkdir(locked, 0o755))
			require.NoError(t, os.Chmod(locked, 0))
			t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
			RunCase(rec(), caseDir(), engineCopyAToB)
			require.Len(t, rec().errors, 1)
			assert.Contains(t, rec().errors[0], "cannot prepare the case")
			assert.Contains(t, rec().errors[0], "locked")
		})

		t.Run("a failure to read a golden file is reported with a stack trace", func(t *testing.T) {
			RunSetup(t)
			readGoldenErrHook.WithError(errors.New("io error")).SetupInTest(t)
			run(t, engineCopyAToB)
			require.Len(t, rec().errors, 1)
			assert.Contains(t, rec().errors[0], "cannot read golden file output/b")
			assert.Contains(t, rec().errors[0], "io error")
			assert.Contains(t, rec().errors[0], "casetest.go")
		})

		t.Run("a failure to read a produced file is reported with a stack trace", func(t *testing.T) {
			RunSetup(t)
			readOutputErrHook.WithError(errors.New("io error")).SetupInTest(t)
			run(t, engineCopyAToB)
			require.Len(t, rec().errors, 1)
			assert.Contains(t, rec().errors[0], "cannot read b")
			assert.Contains(t, rec().errors[0], "io error")
			assert.Contains(t, rec().errors[0], "casetest.go")
		})

		t.Run("a failure while comparing the output is reported with a stack trace", func(t *testing.T) {
			RunSetup(t)
			walkErrHook.WithError(errors.New("walk failed")).SetupInTest(t)
			run(t, engineCopyAToB)
			require.Len(t, rec().errors, 1)
			assert.Contains(t, rec().errors[0], "cannot compare the output")
			assert.Contains(t, rec().errors[0], "walk failed")
			assert.Contains(t, rec().errors[0], "casetest_test.go")
		})
	})

	t.Run("RunCaseWarm", func(t *testing.T) {
		caseDir := Let(t, func(t *testing.T) string { return t.TempDir() })
		rec := Let(t, func(t *testing.T) *recorder { return &recorder{t: t} })
		// runWith runs the case that copies a to b with the fake engine of a test, which
		// is told which run it is (1 or 2), and returns the options of each run.
		runWith := func(t *testing.T, engineFn func(call int, o engine.Options) engine.Result) []engine.Options {
			t.Helper()
			writeCase(t, caseDir(), map[string]string{"a": "hello\n"}, map[string]string{"b": "hello\n"})
			var calls []engine.Options
			RunCaseWarm(rec(), caseDir(), func(ctx context.Context, o engine.Options) engine.Result {
				calls = append(calls, o)
				return engineFn(len(calls), o)
			})
			return calls
		}
		copyAToB := func(_ int, o engine.Options) engine.Result { return engineCopyAToB(context.Background(), o) }

		t.Run("runs the engine twice in the same directory, with the same cache, environment and temporary directory", func(t *testing.T) {
			RunSetup(t)

			calls := runWith(t, copyAToB)

			require.Len(t, calls, 2)
			assert.NotEmpty(t, calls[0].CacheDir)
			assert.Equal(t, calls[0].CacheDir, calls[1].CacheDir)
			assert.Equal(t, calls[0].Dir, calls[1].Dir)
			assert.Equal(t, calls[0].TempDir, calls[1].TempDir)
			assert.Equal(t, calls[0].Env, calls[1].Env)
			assert.Empty(t, rec().errors)
		})

		// countingCopy copies a to b and reports the counts of the run.
		countingCopy := func(ran, restored int) func(int, engine.Options) engine.Result {
			return func(_ int, o engine.Options) engine.Result {
				res := engineCopyAToB(context.Background(), o)
				res.Ran, res.Restored = ran, restored
				return res
			}
		}

		t.Run("a second run that restores what the first run ran passes", func(t *testing.T) {
			RunSetup(t)

			runWith(t, func(call int, o engine.Options) engine.Result {
				if call == 1 {
					return countingCopy(2, 1)(call, o)
				}
				return countingCopy(0, 3)(call, o)
			})

			assert.Empty(t, rec().errors)
		})

		t.Run("reports a second run that runs a target again after a first run that succeeded", func(t *testing.T) {
			RunSetup(t)

			runWith(t, func(call int, o engine.Options) engine.Result {
				if call == 1 {
					return countingCopy(2, 0)(call, o)
				}
				return countingCopy(1, 1)(call, o)
			})

			assert.Equal(t, []string{"second run: the engine ran 1 targets and restored 1, although the first run succeeded and its cache was kept: want 0 and 2"}, rec().errors)
		})

		t.Run("reports a second run that restores fewer targets than the first run handled", func(t *testing.T) {
			RunSetup(t)

			runWith(t, func(call int, o engine.Options) engine.Result {
				if call == 1 {
					return countingCopy(2, 0)(call, o)
				}
				return countingCopy(0, 0)(call, o)
			})

			assert.Contains(t, rec().all(), "want 0 and 2")
		})

		t.Run("a second run that runs a target again is not reported when the first run was expected to fail", func(t *testing.T) {
			RunSetup(t)
			writeTree(t, filepath.Join(caseDir(), "input"), map[string]string{"a": "hello\n"})
			writeTree(t, caseDir(), map[string]string{"case.yml": "exit_code: 1\n"})

			RunCaseWarm(rec(), caseDir(), func(_ context.Context, o engine.Options) engine.Result {
				return engine.Result{ExitCode: 1, Ran: 1}
			})

			assert.Empty(t, rec().errors)
		})

		t.Run("reports a second run with another exit code", func(t *testing.T) {
			RunSetup(t)

			runWith(t, func(call int, o engine.Options) engine.Result {
				if call == 2 {
					return engine.Result{ExitCode: 1}
				}
				return engineCopyAToB(context.Background(), o)
			})

			assert.Contains(t, rec().all(), "second run: the engine exited with code 1, want 0 (as the first run)")
		})

		t.Run("reports files that the second run changes", func(t *testing.T) {
			RunSetup(t)

			runWith(t, func(call int, o engine.Options) engine.Result {
				res := engineCopyAToB(context.Background(), o)
				if call == 2 {
					_ = os.Remove(filepath.Join(o.Dir, "b"))
					_ = os.WriteFile(filepath.Join(o.Dir, "stray"), []byte("x"), 0o644)
				}
				return res
			})

			assert.Contains(t, rec().errors, "second run: missing file b")
			assert.Contains(t, rec().errors, "second run: unexpected file stray: it is not an input and not listed in case.yml (list it in outputs_matching, or in ignore)")
		})

		t.Run("a first run that gave the wrong code is reported once, and the second run is compared with the first", func(t *testing.T) {
			RunSetup(t)

			runWith(t, func(_ int, o engine.Options) engine.Result {
				_ = engineCopyAToB(context.Background(), o)
				return engine.Result{ExitCode: 2}
			})

			require.Len(t, rec().errors, 1)
			assert.Contains(t, rec().errors[0], "the engine exited with code 2, want 0")
		})

		t.Run("a case that cannot be run is reported once, and the engine does not run", func(t *testing.T) {
			RunSetup(t)
			calls := 0

			RunCaseWarm(rec(), filepath.Join(t.TempDir(), "missing"), func(context.Context, engine.Options) engine.Result {
				calls++
				return engine.Result{}
			})

			assert.Equal(t, 0, calls)
			assert.Len(t, rec().errors, 1)
		})
	})

	t.Run("RunCasesWarm", func(t *testing.T) {
		t.Run("runs every case twice", func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range []string{"one", "two"} {
				writeCase(t, filepath.Join(dir, name), map[string]string{"a": name}, map[string]string{"b": name})
			}
			var mu sync.Mutex
			seen := map[string]int{}
			t.Run("group", func(t *testing.T) {
				RunCasesWarm(t, dir, func(ctx context.Context, o engine.Options) engine.Result {
					a, err := os.ReadFile(filepath.Join(o.Dir, "a"))
					if !assert.NoError(t, err) {
						return engine.Result{ExitCode: 1}
					}
					mu.Lock()
					seen[string(a)]++
					mu.Unlock()
					return engineCopyAToB(ctx, o)
				})
			})
			assert.Equal(t, map[string]int{"one": 2, "two": 2}, seen)
		})
	})

	t.Run("Discover", func(t *testing.T) {
		dir := Let(t, func(t *testing.T) string { return t.TempDir() })

		t.Run("lists the case directories in sorted order", func(t *testing.T) {
			RunSetup(t)
			for _, name := range []string{"zeta", "alpha", "mid"} {
				require.NoError(t, os.Mkdir(filepath.Join(dir(), name), 0o755))
			}
			names, err := Discover(dir())
			require.NoError(t, err)
			assert.Equal(t, []string{"alpha", "mid", "zeta"}, names)
		})

		t.Run("skips files and directories named with a dot or an underscore", func(t *testing.T) {
			RunSetup(t)
			for _, name := range []string{"case", ".hidden", "_shared"} {
				require.NoError(t, os.Mkdir(filepath.Join(dir(), name), 0o755))
			}
			require.NoError(t, os.WriteFile(filepath.Join(dir(), "README"), nil, 0o644))
			names, err := Discover(dir())
			require.NoError(t, err)
			assert.Equal(t, []string{"case"}, names)
		})

		t.Run("an empty directory is an error", func(t *testing.T) {
			RunSetup(t)
			_, err := Discover(dir())
			require.Error(t, err)
			assert.Contains(t, err.Error(), "no cases found")
		})

		t.Run("a missing directory is an error", func(t *testing.T) {
			RunSetup(t)
			_, err := Discover(filepath.Join(dir(), "nope"))
			require.Error(t, err)
			assert.Contains(t, err.Error(), "cannot list the cases")
		})
	})

	t.Run("RunCases", func(t *testing.T) {
		t.Run("runs every case once, each on its own input", func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range []string{"one", "two", "three"} {
				writeCase(t, filepath.Join(dir, name), map[string]string{"a": name}, map[string]string{"b": name})
			}
			// Each case's input is its own name; the fake engine records which
			// inputs it saw.
			var mu sync.Mutex
			seen := map[string]int{}
			// The group finishes only after its parallel subtests have, so what
			// the engine saw can be checked once it returns.
			t.Run("group", func(t *testing.T) {
				RunCases(t, dir, func(ctx context.Context, o engine.Options) engine.Result {
					a, err := os.ReadFile(filepath.Join(o.Dir, "a"))
					// assert, not require: this runs in the goroutine of a
					// parallel subtest, not in the one of t.
					if !assert.NoError(t, err) {
						return engine.Result{ExitCode: 1}
					}
					mu.Lock()
					seen[string(a)]++
					mu.Unlock()
					return engineCopyAToB(ctx, o)
				})
			})
			assert.Equal(t, map[string]int{"one": 1, "two": 1, "three": 1}, seen)
		})

		t.Run("a failure to find the cases is reported", func(t *testing.T) {
			var reported string
			reportErrorfHook.WithValue(func(format string, args ...any) {
				reported = fmt.Sprintf(format, args...)
			}).SetupInTest(t)

			RunCases(t, filepath.Join(t.TempDir(), "missing"), engineCopyAToB)

			assert.Contains(t, reported, "cannot list the cases")
		})
	})

	t.Run("RunCaseSymlinks", func(t *testing.T) {
		caseDir := Let(t, func(t *testing.T) string { return t.TempDir() })
		rec := Let(t, func(t *testing.T) *recorder { return &recorder{t: t} })
		AddSetup(t, func(t *testing.T) {
			writeTree(t, filepath.Join(caseDir(), "input"), map[string]string{"a": "hello\n"})
		})

		t.Run("a produced symlink is reported, not followed", func(t *testing.T) {
			RunSetup(t)
			writeTree(t, caseDir(), map[string]string{"output/b": "hello\n", "case.yml": outputsMatching("b")})
			RunCase(rec(), caseDir(), func(_ context.Context, o engine.Options) engine.Result {
				require.NoError(t, os.Symlink("a", filepath.Join(o.Dir, "b")))
				return engine.Result{}
			})
			require.Len(t, rec().errors, 1)
			assert.Equal(t, "b is a symlink; symlinks are not supported yet", rec().errors[0])
		})

		t.Run("a symlinked directory in the middle of the path is reported, not followed", func(t *testing.T) {
			RunSetup(t)
			writeTree(t, caseDir(), map[string]string{"output/dir/b": "hello\n", "case.yml": outputsMatching("dir/b")})
			RunCase(rec(), caseDir(), func(_ context.Context, o engine.Options) engine.Result {
				require.NoError(t, os.MkdirAll(filepath.Join(o.Dir, "real"), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(o.Dir, "real", "b"), []byte("hello\n"), 0o644))
				require.NoError(t, os.Symlink("real", filepath.Join(o.Dir, "dir")))
				return engine.Result{}
			})
			assert.Contains(t, rec().errors, "dir is a symlink; symlinks are not supported yet")
		})

		t.Run("an expected file that is a symlink is reported", func(t *testing.T) {
			RunSetup(t)
			writeTree(t, caseDir(), map[string]string{"output/real": "hello\n", "case.yml": outputsMatching("b", "real")})
			require.NoError(t, os.Symlink("real", filepath.Join(caseDir(), "output", "b")))
			RunCase(rec(), caseDir(), engineCopyAToB)
			assert.Contains(t, rec().all(), "golden file output/b is a symlink")
		})
	})
}
