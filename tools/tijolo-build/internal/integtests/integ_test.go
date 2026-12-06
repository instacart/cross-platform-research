//go:build !notest

package integtests

import (
	"testing"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/casetest"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/engine"
)

func TestIntegration(t *testing.T) {
	t.Run("copy-a-to-b", func(t *testing.T) {
		t.Parallel()
		casetest.RunCase(t, "testdata/copy-a-to-b", engine.Run)
	})
}
