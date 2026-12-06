//go:build !notest

// Package casetest runs integration test cases against the engine.
//
// A case is a directory with an input/ directory (the project the engine is
// run on) and an output/ directory (files that must exist afterwards with
// the same content). The engine never runs on the case itself: input/ is
// copied into a fresh temporary directory first.
package casetest

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/instacart/go-merrors/merrors"
	"github.com/instacart/go-testhooks/testhooks"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/engine"
)

// Hooks that tests use to make the harness's own failure paths happen.
var (
	copyErrHook = testhooks.NewErrHook()
	walkErrHook = testhooks.NewErrHook()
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

// RunCase runs the case in caseDir: it copies caseDir/input to a temporary
// directory, runs the engine there and checks that every file of
// caseDir/output exists in that directory with identical content. Problems
// are reported with t.Errorf.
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

	err := walkErrHook.Apply(filepath.WalkDir(outputDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(outputDir, path)
		if err != nil {
			return merrors.Wrap(err)
		}
		want, err := os.ReadFile(path)
		if err != nil {
			return merrors.Wrap(err)
		}
		got, err := os.ReadFile(filepath.Join(workDir, rel))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			t.Errorf("missing file %s", filepath.ToSlash(rel))
		case err != nil:
			t.Errorf("cannot read %s: %+v", filepath.ToSlash(rel), merrors.Wrap(err))
		case !bytes.Equal(got, want):
			t.Errorf("file %s differs\nwant: %q\n got: %q", filepath.ToSlash(rel), want, got)
		}
		return nil
	}))
	if err != nil {
		t.Errorf("cannot compare the output: %+v", err)
	}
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
