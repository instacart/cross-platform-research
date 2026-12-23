package engine

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"time"

	"github.com/instacart/go-merrors/merrors"
	"github.com/instacart/go-testhooks/testhooks"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/store"
)

// waitDelayHook lets a test shorten how long a cancelled command may keep the
// output streams open.
var waitDelayHook = testhooks.NewValueHook[time.Duration]()

// removeWorktreeErrHook lets a test make the removal of a worktree fail.
var removeWorktreeErrHook = testhooks.NewErrHook()

// runTarget builds one target with the run function of its kind, and returns its
// outputs: the manifest of their files.
func runTarget(ctx context.Context, o Options, rd *runDir, t Target) (manifest.Manifest, error) {
	k, ok := kinds[t.Kind]
	if !ok {
		return manifest.Manifest{}, merrors.Errorf("target %s has unknown kind %q", t.Name, t.Kind)
	}
	return k.run(ctx, o, rd, t)
}

// runExec runs an exec target: it puts the declared inputs in the store and makes
// a fresh worktree from them, runs the command there with the shell and the
// environment of the options, copies the declared outputs to tj-out/<target>/ in
// the project and removes the worktree. The command sees only its inputs.
func runExec(ctx context.Context, o Options, rd *runDir, t Target) (manifest.Manifest, error) {
	spec := t.Spec.(*execSpec)
	worktree, remove, err := rd.newWorktree(t.Name)
	if err != nil {
		return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessagef("target %s: cannot make its worktree", t.Name))
	}
	defer func() {
		if err := removeWorktreeErrHook.Apply(remove()); err != nil {
			fmt.Fprintf(o.Stderr, "tj: target %s: cannot remove its worktree: %v\n", t.Name, err)
		}
	}()
	// The files the command will see are put in the store first, and the worktree
	// is made from them: what the command sees is what the key of the action says,
	// whatever happens to the project meanwhile.
	_, inputs, err := addInputs(rd.cache.store, o.Dir, spec.Inputs, rd.made)
	if err != nil {
		return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessagef("target %s: cannot collect its inputs", t.Name))
	}
	if err := store.Materialize(ctx, rd.cache.store, inputs, worktree, store.Private); err != nil {
		return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessagef("target %s: cannot fill its worktree", t.Name))
	}
	action := actionKeyOf(inputs, t, spec, o.Env)

	// An action that was answered before is not run again: its outputs come from
	// the cache. A file that went away since the lookup also makes it a miss.
	m, mk, hit, err := rd.cache.lookup(action)
	if err != nil {
		return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessagef("target %s: cannot look up its action", t.Name))
	}
	if hit {
		err := rd.cache.restoreTarget(ctx, o.Stderr, o.Dir, t.Name, len(spec.Outputs) > 0, mk)
		if err == nil {
			rd.restored.Add(1)
			return m, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessagef("target %s: cannot restore its outputs", t.Name))
		}
	}

	rd.ran.Add(1)
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", spec.Command)
	cmd.Dir = worktree
	cmd.Env = o.Env
	if cmd.Env == nil {
		cmd.Env = []string{} // nil would make os/exec inherit the process environment
	}
	// Cancelling ctx stops the whole process group of the shell (within the
	// grace period of killGroupOnCancel; this delay must stay longer than it),
	// but a command that left the group may keep the output streams open, so do
	// not wait for them for long after that.
	kill := o.Kill
	if kill == nil {
		kill = context.Background()
	}
	finished := killGroupOnCancel(cmd, kill)
	cmd.WaitDelay = waitDelayHook.Apply(10 * time.Second)
	// The output of the command goes to the output of tj line by line, each
	// line starting with the name of the target.
	var logMu sync.Mutex
	stdout := newLinePrefixer(o.Stdout, t.Name+" | ", &logMu)
	stderr := newLinePrefixer(o.Stderr, t.Name+" | ", &logMu)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err = cmd.Run()
	finished()
	if flushErr := errors.Join(stdout.Flush(), stderr.Flush()); err == nil && flushErr != nil {
		err = flushErr
	}
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		m, err := extractOutputs(ctx, o.Stderr, worktree, o.Dir, t.Name, spec.Outputs, rd.cache.keepOutputs)
		if err != nil {
			return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessagef("target %s: cannot collect its outputs", t.Name))
		}
		if err := rd.cache.record(action, m); err != nil {
			return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessagef("target %s: cannot record its action", t.Name))
		}
		if err := rd.cache.check(o.Stderr, t.Name, action, m); err != nil {
			return manifest.Manifest{}, err
		}
		return m, nil
	case errors.As(err, &exitErr):
		// The text is the whole message; exitErr stays reachable with errors.As.
		return manifest.Manifest{}, merrors.Wrap(exitErr, merrors.WithMessagef("target %s failed: %v", t.Name, exitErr), merrors.OmitWrappedMessage())
	default:
		return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessagef("target %s: cannot run the command", t.Name))
	}
}
