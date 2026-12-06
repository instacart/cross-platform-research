// Package engine holds the tijolo build engine and the entry point used by
// the tj command.
package engine

import (
	"fmt"
	"io"
	"os"
)

// Main is the entry point of the tj command. For now it ignores its
// arguments, prints a greeting and returns the process exit code.
func Main() int {
	return run(os.Stdout)
}

func run(stdout io.Writer) int {
	fmt.Fprintln(stdout, "Hello world")
	return 0
}
