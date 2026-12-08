// Package engine holds the tijolo build engine. The tj command (cmd/tj) builds
// Options from the process and calls Run.
package engine

import (
	"context"
	"fmt"
	"io"
)

// Options is everything Run needs. Nothing is read from the process (no
// os.Args, no working directory, no environment, no global state), so callers
// such as tests can run several engines at once.
type Options struct {
	// Dir is the project directory the engine works in.
	Dir string
	// Args are the command line arguments after the program name. The
	// engine ignores them for now.
	Args []string
	// TempDir is the directory under which the engine makes the temporary
	// directories its actions run in (tj-<random>/worktree). It is required.
	TempDir string
	// Env is the environment of the commands the engine runs, as a list of
	// "KEY=value" strings. A nil Env means an empty environment: nothing is
	// inherited from the process.
	Env []string
	// Stdout and Stderr receive the engine's output and the output of the
	// commands it runs.
	Stdout, Stderr io.Writer
}

// Result is what Run reports back to its caller.
type Result struct {
	// ExitCode is 0 on success and non-zero when the run failed.
	ExitCode int
}

// Run reads tijolo-build.yml in o.Dir and runs its targets in dependency
// order (see Config.Targets), stopping at the first one that fails.
func Run(ctx context.Context, o Options) Result {
	cfg, err := loadConfig(o.Dir)
	if err != nil {
		fmt.Fprintf(o.Stderr, "tj: %v\n", err)
		return Result{ExitCode: 1}
	}
	for _, target := range cfg.Targets {
		if err := runTarget(ctx, o, target); err != nil {
			fmt.Fprintf(o.Stderr, "tj: %v\n", err)
			return Result{ExitCode: 1}
		}
	}
	return Result{}
}
