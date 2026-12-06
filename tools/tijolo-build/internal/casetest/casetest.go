//go:build !notest

// Package casetest runs integration test cases against the engine.
//
// A case is a directory with an input/ directory (the project the engine is
// run on), an output/ directory (golden files) and a case.yml that says what
// the run must produce: the paths listed in outputs_matching must exist
// afterwards with the same content as the golden file with the same path. A
// golden file that case.yml does not list is an error. The engine never runs
// on the case itself: input/ is copied into a fresh temporary directory
// first.
package casetest

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/instacart/go-merrors/merrors"
	"github.com/instacart/go-testhooks/testhooks"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/engine"
)

// Hooks that tests use to make the harness's own failure paths happen.
var (
	copyErrHook = testhooks.NewErrHook()
	walkErrHook = testhooks.NewErrHook()
	// reportDiscoverErrHook replaces how RunCases reports a failure to find
	// the cases, so that a test can observe it instead of failing.
	reportDiscoverErrHook = testhooks.NewValueHook[func(t *testing.T, err error)]()
)

// T is the part of *testing.T that RunCase uses. It is an interface so that
// the harness itself can be tested with a recorder.
type T interface {
	Helper()
	Errorf(format string, args ...any)
	TempDir() string
}

// RunFunc is the engine under test.
type RunFunc func(ctx context.Context, o engine.Options) engine.Result

// Discover returns the names of the cases in dir: its subdirectories, sorted,
// except the ones whose name starts with "." or "_" (reserved for shared
// files). Symlinks are not followed: a symlink to a directory is not a case.
// It is an error for dir to hold no case at all, so that an empty or
// misspelled directory cannot make a test pass silently.
func Discover(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, merrors.Wrap(err, merrors.WithMessagef("cannot list the cases in %s", dir))
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && !strings.HasPrefix(e.Name(), "_") {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		return nil, merrors.Errorf("no cases found in %s", dir)
	}
	sort.Strings(names)
	return names, nil
}

// RunCases runs every case found in dir as a parallel subtest named after
// its directory, so that one case can be run with
// go test -run 'TestName/case-name'.
func RunCases(t *testing.T, dir string, run RunFunc) {
	t.Helper()
	names, err := Discover(dir)
	if err != nil {
		report := reportDiscoverErrHook.Apply(func(t *testing.T, err error) { t.Errorf("%+v", err) })
		report(t, err)
		return
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			RunCase(t, filepath.Join(dir, name), run)
		})
	}
}

// RunCase runs the case in caseDir: it reads case.yml, copies
// caseDir/input to a temporary directory, runs the engine there and checks
// the result against case.yml. Problems are reported with t.Errorf.
func RunCase(t T, caseDir string, run RunFunc) {
	t.Helper()
	inputDir := filepath.Join(caseDir, "input")
	outputDir := filepath.Join(caseDir, "output")
	for _, d := range []string{inputDir, outputDir} {
		if info, err := os.Stat(d); err != nil || !info.IsDir() {
			t.Errorf("case %s has no %s directory", caseDir, filepath.Base(d))
			return
		}
	}

	c, err := loadCase(caseDir)
	if err != nil {
		t.Errorf("%+v", err)
		return
	}

	workDir := t.TempDir()
	if err := copyErrHook.Apply(copyTree(inputDir, workDir)); err != nil {
		t.Errorf("cannot prepare the case: %+v", err)
		return
	}

	var stdout, stderr bytes.Buffer
	res := run(context.Background(), engine.Options{Dir: workDir, Stdout: &stdout, Stderr: &stderr})
	if res.ExitCode != 0 {
		t.Errorf("the engine exited with code %d\nstdout: %s\nstderr: %s", res.ExitCode, stdout.String(), stderr.String())
	}

	listed := map[string]bool{}
	for _, rel := range c.OutputsMatching {
		listed[rel] = true
		checkOutput(t, outputDir, workDir, rel)
	}

	err = walkErrHook.Apply(filepath.WalkDir(outputDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(outputDir, path)
		if err != nil {
			return merrors.Wrap(err)
		}
		if rel = filepath.ToSlash(rel); !listed[rel] {
			t.Errorf("unused golden file output/%s: it is not listed in case.yml", rel)
		}
		return nil
	}))
	if err != nil {
		t.Errorf("cannot compare the output: %+v", err)
	}
}

// checkOutput checks that the file rel of the run directory has the content
// of the golden file with the same path in outputDir.
func checkOutput(t T, outputDir, workDir, rel string) {
	t.Helper()
	if link := symlinkIn(outputDir, rel); link != "" {
		t.Errorf("golden file output/%s is a symlink; symlinks are not supported yet", link)
		return
	}
	want, err := os.ReadFile(filepath.Join(outputDir, filepath.FromSlash(rel)))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		t.Errorf("golden file output/%s not found", rel)
		return
	case err != nil:
		t.Errorf("cannot read golden file output/%s: %+v", rel, merrors.Wrap(err))
		return
	}
	if link := symlinkIn(workDir, rel); link != "" {
		t.Errorf("%s is a symlink; symlinks are not supported yet", link)
		return
	}
	got, err := os.ReadFile(filepath.Join(workDir, filepath.FromSlash(rel)))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		t.Errorf("missing file %s", rel)
	case err != nil:
		t.Errorf("cannot read %s: %+v", rel, merrors.Wrap(err))
	case !bytes.Equal(got, want):
		t.Errorf("file %s differs\nwant: %q\n got: %q", rel, want, got)
	}
}

// symlinkIn returns the first component of rel (as a path relative to dir,
// with forward slashes) that is a symlink in dir, or "" if there is none.
// Checking every component matters: reading dir/rel would silently follow a
// symlinked directory in the middle of the path.
func symlinkIn(dir, rel string) string {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i := range parts {
		sub := strings.Join(parts[:i+1], "/")
		info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(sub)))
		if err != nil {
			return ""
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return sub
		}
	}
	return ""
}

// copyTree copies the directory tree under src into the existing directory
// dst, keeping file permissions.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return merrors.Wrap(err)
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return merrors.Wrap(err)
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return merrors.Wrap(err)
		}
		switch {
		case d.IsDir():
			return merrors.Wrap(os.MkdirAll(target, 0o755))
		case info.Mode().IsRegular():
			data, err := os.ReadFile(path)
			if err != nil {
				return merrors.Wrap(err)
			}
			return merrors.Wrap(os.WriteFile(target, data, info.Mode().Perm()))
		default:
			return merrors.Errorf("unsupported file type for %s", rel)
		}
	})
}
