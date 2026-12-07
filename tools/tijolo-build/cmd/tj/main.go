// Command tj is the tijolo command line. It builds the engine's options from
// the process and runs it; everything else lives in internal/engine.
package main

import (
	"context"
	"os"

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
	// The project is the current directory.
	res := run(context.Background(), engine.Options{Dir: ".", Args: os.Args[1:], TempDir: os.TempDir(), Env: os.Environ(), Stdout: os.Stdout, Stderr: os.Stderr})
	exit(res.ExitCode)
}
