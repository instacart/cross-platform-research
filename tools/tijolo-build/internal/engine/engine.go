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
	"time"

	"github.com/instacart/go-merrors/merrors"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/actioncache"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/store"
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
	// CacheDir is the directory of the cache, where the outputs of the targets
	// are kept between runs. Empty means no cache: nothing is kept.
	CacheDir string
	// Store and Actions are a cache that the caller made, in place of CacheDir: the
	// blobs of the outputs are kept in Store, and the action of each target is
	// recorded in Actions. They go together, and are not given with CacheDir.
	Store   store.Store
	Actions actioncache.ActionCache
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
	// Ran is how many targets ran their command, including one that failed.
	Ran int
	// Restored is how many targets were not run because the cache already
	// had the outputs of their action.
	Restored int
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
	c, err := cacheOf(o, cmd.actions(), time.Now())
	if err != nil {
		return fail(o, err)
	}
	if c == nil && cmd.checkDeterminism {
		return fail(o, merrors.Errorf("--check-determinism needs a cache to compare with, and there is none"))
	}
	rd, err := newRunDir(o.TempDir, cmd.keep)
	if err != nil {
		return fail(o, err)
	}
	rd.cache = c
	cleanStaging(o.Dir, o.Stderr, time.Now())
	res := Result{}
	runOptions := o
	if cmd.name == "resolve" {
		// Standard output is for the key alone, so that it can be read by a program.
		runOptions.Stdout = o.Stderr
	}
	made := map[string]manifest.Manifest{} // the outputs of each target that ran
	for _, target := range targets {
		outs, err := runTarget(ctx, runOptions, rd, target)
		if err != nil {
			res = fail(o, err)
			break
		}
		made[target.Name] = outs
	}
	res.Ran, res.Restored = int(rd.ran.Load()), int(rd.restored.Load())
	if cmd.name == "resolve" && res.ExitCode == 0 {
		if err := printResolved(o.Stdout, cmd.targets[0], cmd.file, made[cmd.targets[0]]); err != nil {
			res = fail(o, err)
		}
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

// printResolved prints what tj resolve was asked for: the key of the outputs of the
// target, or of the file of them at path.
func printResolved(w io.Writer, target, path string, outs manifest.Manifest) error {
	if path == "" {
		k, err := outs.Key()
		if err != nil {
			return merrors.Wrap(err, merrors.WithMessagef("target %s: cannot make the key of its outputs", target))
		}
		fmt.Fprintln(w, k)
		return nil
	}
	if k, ok := outs.Entries[path]; ok {
		fmt.Fprintln(w, k)
		return nil
	}
	for entry := range outs.Entries {
		if strings.HasPrefix(entry, path+"/") {
			return merrors.Errorf("%s is a directory in the outputs of :%s, not a file (directories are not supported yet)", path, target)
		}
	}
	return merrors.Errorf("%s is not in the outputs of :%s", path, target)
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
