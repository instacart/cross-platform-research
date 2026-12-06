// Command tj is the tijolo command line. It only wires the process to the
// engine; everything else lives in internal/engine.
package main

import (
	"os"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/engine"
)

func main() {
	os.Exit(engine.Main())
}
