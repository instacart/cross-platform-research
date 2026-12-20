//go:build !notest

package integtests

import (
	"testing"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/casetest"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/engine"
)

func TestIntegration(t *testing.T) {
	casetest.RunCases(t, "testdata", engine.Run)
}

// Every case again, with a cache: run twice in the same directory, the second
// time warm. It must give the same result, without running a command again.
func TestIntegrationWarm(t *testing.T) {
	casetest.RunCasesWarm(t, "testdata", engine.Run)
}
