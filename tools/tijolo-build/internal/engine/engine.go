// Package engine holds the tijolo build engine and the entry point used by
// the tj command.
package engine

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/instacart/go-merrors/merrors"
)

// Options is everything Run needs. Nothing is read from the process (no
// os.Args, no working directory, no global state), so callers such as tests
// can run several engines at once.
type Options struct {
	// Dir is the project directory the engine works in.
	Dir string
	// Stdout and Stderr receive the engine's output.
	Stdout, Stderr io.Writer
}

// Result is what Run reports back to its caller.
type Result struct {
	// ExitCode is 0 on success and non-zero when the run failed.
	ExitCode int
}

// Main is the entry point of the tj command. It builds Options from the
// process, runs the engine and returns the process exit code. For now it
// ignores the command line arguments.
func Main() int {
	dir, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "tj: %v\n", err)
		return 1
	}
	return Run(context.Background(), Options{Dir: dir, Stdout: os.Stdout, Stderr: os.Stderr}).ExitCode
}

// Run runs the engine. For now it only copies the file a to the file b in
// o.Dir; this is a placeholder until the engine reads its configuration.
func Run(ctx context.Context, o Options) Result {
	if err := copyFile(filepath.Join(o.Dir, "a"), filepath.Join(o.Dir, "b")); err != nil {
		fmt.Fprintf(o.Stderr, "tj: %v\n", err)
		return Result{ExitCode: 1}
	}
	return Result{}
}

func copyFile(from, to string) error {
	info, err := os.Stat(from)
	if err != nil {
		return merrors.Wrap(err, merrors.WithMessagef("cannot read %s", filepath.Base(from)))
	}
	data, err := os.ReadFile(from)
	if err != nil {
		return merrors.Wrap(err, merrors.WithMessagef("cannot read %s", filepath.Base(from)))
	}
	if err := os.WriteFile(to, data, info.Mode().Perm()); err != nil {
		return merrors.Wrap(err, merrors.WithMessagef("cannot write %s", filepath.Base(to)))
	}
	return nil
}
