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
