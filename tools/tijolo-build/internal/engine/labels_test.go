//go:build !notest

package engine

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/label"
)

func TestLabels(t *testing.T) {
	t.Run("targetName", func(t *testing.T) {
		for _, tc := range []struct {
			in          string
			name        string
			unsupported string
		}{
			{":a", "a", ""},
			{":a-1_b", "a-1_b", ""},
			{":a:/x", "", "refers to a part of the outputs of a target, which is not supported yet; use :a for all of them"},
			{":a:files", "", "refers to a part of the outputs of a target, which is not supported yet; use :a for all of them"},
			{":a:files:/x", "", "refers to a part of the outputs of a target, which is not supported yet; use :a for all of them"},
			{"./d:a", "", "refers to a target in another directory, which is not supported yet (there is one tijolo-build.yml)"},
			{"./d:a:/x", "", "refers to a target in another directory, which is not supported yet (there is one tijolo-build.yml)"},
		} {
			t.Run(tc.in, func(t *testing.T) {
				l, err := label.Parse(tc.in)
				require.NoError(t, err)

				name, unsupported := targetName(l)

				assert.Equal(t, tc.name, name)
				assert.Equal(t, tc.unsupported, unsupported)
			})
		}
	})

	t.Run("dependency", func(t *testing.T) {
		for _, tc := range []struct {
			in   string
			name string
			ok   bool
		}{
			{":a", "a", true},
			{":a-1_b", "a-1_b", true},
			{"src/a.txt", "", false},
			{"a:b", "", false},
			{"./d:a", "", false},
			{":a:/x", "", false},
			{":a:files", "", false},
			{":", "", false},
			{": a", "", false},
		} {
			t.Run(tc.in, func(t *testing.T) {
				name, ok := dependency(tc.in)

				assert.Equal(t, tc.name, name)
				assert.Equal(t, tc.ok, ok)
			})
		}
	})
}
