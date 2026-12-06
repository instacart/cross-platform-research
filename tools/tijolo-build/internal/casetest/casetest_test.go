//go:build !notest

package casetest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

func TestRunCase(t *testing.T) {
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
}
