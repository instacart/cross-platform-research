// Command tj is the tijolo command line. It builds the engine's options from
// the process and runs it; everything else lives in internal/engine.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/instacart/go-merrors/merrors"
	"github.com/instacart/go-testhooks/testhooks"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/engine"
)

// Hooks that tests use to run main without touching the process.
var (
	runHook  = testhooks.NewValueHook[func(context.Context, engine.Options) engine.Result]()
	exitHook = testhooks.NewValueHook[func(int)]()
)

func main() {
	run := runHook.Apply(engine.Run)
	exit := exitHook.Apply(os.Exit)
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	ctx, kill := signalContexts(signals, signal.Stop)
	// The project is the current directory.
	dir, err := cacheDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "tj: %v\n", err)
		exit(1)
		return
	}
	res := run(ctx, engine.Options{Dir: ".", Args: os.Args[1:], TempDir: os.TempDir(), CacheDir: dir, Env: os.Environ(), Stdout: os.Stdout, Stderr: os.Stderr, Kill: kill})
	exit(res.ExitCode)
}

// cacheDir is the directory of the cache of the user: tijolo-build in the user's
// cache directory ($XDG_CACHE_HOME or ~/.cache on Linux). It is an error when
// there is none (no home directory): tj needs a cache.
func cacheDir() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", merrors.Wrap(err, merrors.WithMessagef("cannot find the cache directory (set XDG_CACHE_HOME): %v", err), merrors.OmitWrappedMessage())
	}
	return filepath.Join(dir, "tijolo-build"), nil
}

// signalContexts turns the signals that ask tj to stop into two contexts: the
// first signal cancels the first one (stop, and let the commands finish within
// a grace period) and the second signal cancels the other one (kill the
// commands at once). After the second one it calls release, which gives the
// signals back to the system so that a third one ends tj itself.
func signalContexts(signals chan os.Signal, release func(chan<- os.Signal)) (stop, kill context.Context) {
	stop, cancelStop := context.WithCancel(context.Background())
	kill, cancelKill := context.WithCancel(context.Background())
	go func() {
		<-signals
		cancelStop()
		<-signals
		cancelKill()
		release(signals)
	}()
	return stop, kill
}
