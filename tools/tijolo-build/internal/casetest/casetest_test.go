//go:build !notest

package casetest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/instacart/go-merrors/merrors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	. "github.com/instacart/go-testsetup/testsetup"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/engine"
)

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

// writeTree creates the files (path to content) under dir.
func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	for name, content := range files {
		path := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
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
			writeTree(t, filepath.Join(caseDir(), "input"), input)
			writeTree(t, filepath.Join(caseDir(), "output"), output)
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
				require.NoError(t, os.MkdirAll(filepath.Join(o.Dir, "dir/sub"), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(o.Dir, "dir/sub/b"), []byte("x"), 0o644))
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

		t.Run("reports a case without output", func(t *testing.T) {
			RunSetup(t)
			writeTree(t, filepath.Join(caseDir(), "input"), input)
			RunCase(rec(), caseDir(), engineCopyAToB)
			require.Len(t, rec().errors, 1)
			assert.Contains(t, rec().errors[0], "has no output directory")
		})

		t.Run("reports a case without input", func(t *testing.T) {
			RunSetup(t)
			writeTree(t, filepath.Join(caseDir(), "output"), output)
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
			require.Len(t, rec().errors, 1)
			assert.Contains(t, rec().errors[0], "cannot read dir/b")
		})

		t.Run("reports an input that cannot be copied", func(t *testing.T) {
			RunSetup(t)
			writeTree(t, filepath.Join(caseDir(), "output"), output)
			writeTree(t, filepath.Join(caseDir(), "input"), input)
			require.NoError(t, os.Symlink("a", filepath.Join(caseDir(), "input", "link")))
			RunCase(rec(), caseDir(), engineCopyAToB)
			require.Len(t, rec().errors, 1)
			assert.Contains(t, rec().errors[0], "cannot prepare the case")
			assert.Contains(t, rec().errors[0], "unsupported file type for link")
		})

		t.Run("a failure while preparing the case is reported with a stack trace", func(t *testing.T) {
			RunSetup(t)
			copyErrHook.WithError(merrors.New("disk on fire")).SetupInTest(t)
			run(t, engineCopyAToB)
			require.Len(t, rec().errors, 1)
			assert.Contains(t, rec().errors[0], "cannot prepare the case")
			assert.Contains(t, rec().errors[0], "disk on fire")
			assert.Contains(t, rec().errors[0], "casetest_test.go")
		})

		t.Run("a failure while comparing the output is reported with a stack trace", func(t *testing.T) {
			RunSetup(t)
			walkErrHook.WithError(merrors.New("walk failed")).SetupInTest(t)
			run(t, engineCopyAToB)
			require.Len(t, rec().errors, 1)
			assert.Contains(t, rec().errors[0], "cannot compare the output")
			assert.Contains(t, rec().errors[0], "walk failed")
			assert.Contains(t, rec().errors[0], "casetest_test.go")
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
				writeTree(t, filepath.Join(dir, name, "input"), map[string]string{"a": name})
				writeTree(t, filepath.Join(dir, name, "output"), map[string]string{"b": name})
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
			var reported error
			reportDiscoverErrHook.WithValue(func(_ *testing.T, err error) { reported = err }).SetupInTest(t)

			RunCases(t, filepath.Join(t.TempDir(), "missing"), engineCopyAToB)

			require.Error(t, reported)
			assert.Contains(t, reported.Error(), "cannot list the cases")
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
			writeTree(t, filepath.Join(caseDir(), "output"), map[string]string{"b": "hello\n"})
			RunCase(rec(), caseDir(), func(_ context.Context, o engine.Options) engine.Result {
				require.NoError(t, os.Symlink("a", filepath.Join(o.Dir, "b")))
				return engine.Result{}
			})
			require.Len(t, rec().errors, 1)
			assert.Equal(t, "b is a symlink; symlinks are not supported yet", rec().errors[0])
		})

		t.Run("a symlinked directory in the middle of the path is reported, not followed", func(t *testing.T) {
			RunSetup(t)
			writeTree(t, filepath.Join(caseDir(), "output"), map[string]string{"dir/b": "hello\n"})
			RunCase(rec(), caseDir(), func(_ context.Context, o engine.Options) engine.Result {
				require.NoError(t, os.MkdirAll(filepath.Join(o.Dir, "real"), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(o.Dir, "real", "b"), []byte("hello\n"), 0o644))
				require.NoError(t, os.Symlink("real", filepath.Join(o.Dir, "dir")))
				return engine.Result{}
			})
			require.Len(t, rec().errors, 1)
			assert.Equal(t, "dir is a symlink; symlinks are not supported yet", rec().errors[0])
		})

		t.Run("an expected file that is a symlink is reported", func(t *testing.T) {
			RunSetup(t)
			writeTree(t, filepath.Join(caseDir(), "output"), map[string]string{"real": "hello\n"})
			require.NoError(t, os.Symlink("real", filepath.Join(caseDir(), "output", "b")))
			RunCase(rec(), caseDir(), engineCopyAToB)
			assert.Contains(t, rec().all(), "expected file b is a symlink")
		})
	})
}
