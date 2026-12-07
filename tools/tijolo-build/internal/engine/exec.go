package engine

import (
	"context"
	"errors"
	"os/exec"
	"time"

	"github.com/instacart/go-merrors/merrors"
	"github.com/instacart/go-testhooks/testhooks"
)

// waitDelayHook lets a test shorten how long a cancelled command may keep the
// output streams open.
var waitDelayHook = testhooks.NewValueHook[time.Duration]()

// runTarget builds one target with the run function of its kind.
func runTarget(ctx context.Context, o Options, t Target) error {
	k, ok := kinds[t.Kind]
	if !ok {
		return merrors.Errorf("target %s has unknown kind %q", t.Name, t.Kind)
	}
	return k.run(ctx, o, t)
}

// runExec runs the command of an exec target with the shell, in the project
// directory, with the environment of the options.
func runExec(ctx context.Context, o Options, t Target) error {
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", t.Spec.(*execSpec).Command)
	cmd.Dir = o.Dir
	cmd.Env = o.Env
	if cmd.Env == nil {
		cmd.Env = []string{} // nil would make os/exec inherit the process environment
	}
	// When ctx is cancelled only the shell is killed; a command it started may keep the
	// output streams open, so do not wait for them for long.
	cmd.WaitDelay = waitDelayHook.Apply(5 * time.Second)
	cmd.Stdout = o.Stdout
	cmd.Stderr = o.Stderr
	err := cmd.Run()
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &exitErr):
		// The text is the whole message; exitErr stays reachable with errors.As.
		return merrors.Wrap(exitErr, merrors.WithMessagef("target %s failed: %v", t.Name, exitErr), merrors.OmitWrappedMessage())
	default:
		return merrors.Wrap(err, merrors.WithMessagef("target %s: cannot run the command", t.Name))
	}
}
