// Package engine holds the tijolo build engine. The tj command (cmd/tj) builds
// Options from the process and calls Run.
package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
)

// Options is everything Run needs. Nothing is read from the process (no
// os.Args, no working directory, no environment, no global state), so callers
// such as tests can run several engines at once.
type Options struct {
	// Dir is the project directory the engine works in.
	Dir string
	// Args are the command line arguments after the program name (see usage).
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
	// Kill, once it is done, ends the grace period of the commands that are
	// being stopped: they are killed at once. It only takes effect after the
	// context passed to Run has been cancelled, which is what starts stopping
	// them. Nil means never.
	Kill context.Context
}

// Result is what Run reports back to its caller.
type Result struct {
	// ExitCode is 0 on success, 1 when the run failed and 2 for a mistake on
	// the command line.
	ExitCode int
}

// Run does what the command line in o.Args says: by default it reads
// tijolo-build.yml in o.Dir and runs its targets in dependency order (see
// Config.Targets), stopping at the first one that fails; with target names
// it runs those targets and the ones they use. tj resolve does the same for one
// target and then prints the key of its outputs.
func Run(ctx context.Context, o Options) Result {
	cmd, err := parseArgs(o.Args)
	if err != nil {
		return fail(o, err)
	}
	if cmd.name == "help" {
		printUsage(o.Stdout)
		return Result{}
	}
	cfg, err := loadConfig(o.Dir)
	if err != nil {
		return fail(o, err)
	}
	if cmd.name == "list" {
		listTargets(o.Stdout, cfg.Targets)
		return Result{}
	}
	targets, err := selectTargets(cfg, cmd.targets)
	if err != nil {
		return fail(o, err)
	}
	rd, err := newRunDir(o.TempDir, cmd.keep)
	if err != nil {
		return fail(o, err)
	}
	res := Result{}
	runOptions := o
	if cmd.name == "resolve" {
		// Standard output is for the key alone, so that it can be read by a program.
		runOptions.Stdout = o.Stderr
	}
	keys := map[string]key.Key{} // the key of the outputs of each target that ran
	for _, target := range targets {
		k, err := runTarget(ctx, runOptions, rd, target)
		if err != nil {
			res = fail(o, err)
			break
		}
		keys[target.Name] = k
	}
	if cmd.name == "resolve" && res.ExitCode == 0 {
		fmt.Fprintln(o.Stdout, keys[cmd.targets[0]])
	}
	if cmd.keep {
		fmt.Fprintf(o.Stderr, "tj: the worktrees of the actions were kept in %s\ntj: to remove them: rm -rf %s %s\n", rd.path, shellQuote(rd.path), shellQuote(rd.marker))
	} else if err := rd.close(); err != nil {
		fmt.Fprintf(o.Stderr, "tj: %v\n", err)
	}
	if ctx.Err() == nil { // a cancelled build exits at once; the next one cleans
		cleanOldRuns(filepath.Dir(rd.path), rd.marker, o.Stderr)
	}
	return res
}

// fail prints an error as tj reports it, with the usage text after a mistake on
// the command line, and returns the result for it.
func fail(o Options, err error) Result {
	fmt.Fprintf(o.Stderr, "tj: %v\n", err)
	var usageErr *usageError
	if errors.As(err, &usageErr) {
		printUsage(o.Stderr)
		return Result{ExitCode: 2}
	}
	return Result{ExitCode: 1}
}

// shellQuote quotes a string for a shell: in single quotes, where nothing is
// special, and a single quote inside is written by closing the quoted text,
// adding a backslash and a quote, and opening the quoted text again.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
