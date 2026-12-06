// Package engine holds the tijolo build engine. The tj command (cmd/tj) builds
// Options from the process and calls Run.
package engine

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/instacart/go-merrors/merrors"
	"github.com/instacart/go-testhooks/testhooks"
)

// Hooks that tests use to make file operation failures happen.
var (
	statErrHook  = testhooks.NewErrHook()
	readErrHook  = testhooks.NewErrHook()
	writeErrHook = testhooks.NewErrHook()
)

// Options is everything Run needs. Nothing is read from the process (no
// os.Args, no working directory, no global state), so callers such as tests
// can run several engines at once.
type Options struct {
	// Dir is the project directory the engine works in.
	Dir string
	// Args are the command line arguments after the program name. The
	// engine ignores them for now.
	Args []string
	// Stdout and Stderr receive the engine's output.
	Stdout, Stderr io.Writer
}

// Result is what Run reports back to its caller.
type Result struct {
	// ExitCode is 0 on success and non-zero when the run failed.
	ExitCode int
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
	if err = statErrHook.Apply(err); err != nil {
		return merrors.Wrap(err, merrors.WithMessagef("cannot read %s", filepath.Base(from)))
	}
	data, err := os.ReadFile(from)
	if err = readErrHook.Apply(err); err != nil {
		return merrors.Wrap(err, merrors.WithMessagef("cannot read %s", filepath.Base(from)))
	}
	if err := writeErrHook.Apply(os.WriteFile(to, data, info.Mode().Perm())); err != nil {
		return merrors.Wrap(err, merrors.WithMessagef("cannot write %s", filepath.Base(to)))
	}
	return nil
}
