//go:build !notest

package engine

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGraph(t *testing.T) {
	// target builds an exec target that uses the outputs of the targets in uses and produces out (if any).
	target := func(name string, uses []string, out ...string) Target {
		inputs := make([]string, len(uses))
		for i, u := range uses {
			inputs[i] = ":" + u
		}
		return Target{Name: name, Kind: "exec", Spec: &execSpec{Command: "true", Inputs: inputs, Outputs: out}}
	}

	t.Run("references to targets listed before are fine, whatever the number of targets in between", func(t *testing.T) {
		require.NoError(t, checkReferences([]Target{
			target("gen", nil, "gen.out"),
			target("other", nil),
			target("lib", []string{"gen"}, "lib.out"),
			target("app", []string{"lib", "gen"}),
		}))
	})

	t.Run("a reference to a target that does not exist is an error", func(t *testing.T) {
		err := checkReferences([]Target{target("a", []string{"nope"})})

		require.Error(t, err)
		assert.Equal(t, `tijolo-build.yml: target a: input ":nope" refers to a target that does not exist`, err.Error())
	})

	t.Run("a reference to a target without outputs is an error", func(t *testing.T) {
		err := checkReferences([]Target{target("b", nil), target("a", []string{"b"})})

		require.Error(t, err)
		assert.Contains(t, err.Error(), `input ":b" refers to a target that declares no outputs`)
	})

	t.Run("a reference to a target listed later, or to the target itself, is an error", func(t *testing.T) {
		for name, targets := range map[string][]Target{
			"later":  {target("a", []string{"b"}), target("b", nil, "o")},
			"itself": {target("a", []string{"a"}, "o")},
		} {
			t.Run(name, func(t *testing.T) {
				err := checkReferences(targets)

				require.Error(t, err)
				assert.Contains(t, err.Error(), "refers to a target that is not listed before it")
			})
		}
	})

	t.Run("a kind without references or outputs is fine, and cannot be referenced", func(t *testing.T) {
		kinds["plain"] = kind{newSpec: func() Spec { return &execSpec{} }}
		t.Cleanup(func() { delete(kinds, "plain") })
		plain := Target{Name: "p", Kind: "plain", Spec: &execSpec{}}

		require.NoError(t, checkReferences([]Target{plain, target("a", nil)}))

		err := checkReferences([]Target{plain, target("a", []string{"p"})})
		require.Error(t, err)
		assert.Contains(t, err.Error(), `input ":p" refers to a target that declares no outputs`)
	})
}
