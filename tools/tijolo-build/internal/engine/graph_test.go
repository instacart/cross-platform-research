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
	names := func(targets []Target) []string {
		var out []string
		for _, t := range targets {
			out = append(out, t.Name)
		}
		return out
	}

	t.Run("targets without references keep the order of the file", func(t *testing.T) {
		ordered, err := orderTargets([]Target{target("c", nil), target("a", nil), target("b", nil)})

		require.NoError(t, err)
		assert.Equal(t, []string{"c", "a", "b"}, names(ordered))
	})

	t.Run("a target is preceded by the targets it uses, and the rest keep the order of the file", func(t *testing.T) {
		ordered, err := orderTargets([]Target{
			target("app", []string{"lib", "gen"}),
			target("lib", []string{"gen"}, "lib.out"),
			target("other", nil),
			target("gen", nil, "gen.out"),
		})

		require.NoError(t, err)
		assert.Equal(t, []string{"gen", "lib", "app", "other"}, names(ordered))
	})

	t.Run("the targets used are visited in the order the inputs list them", func(t *testing.T) {
		ordered, err := orderTargets([]Target{
			target("app", []string{"b", "a"}),
			target("a", nil, "a.out"),
			target("b", nil, "b.out"),
		})

		require.NoError(t, err)
		assert.Equal(t, []string{"b", "a", "app"}, names(ordered))
	})

	t.Run("a diamond runs the shared target once and first", func(t *testing.T) {
		ordered, err := orderTargets([]Target{
			target("d", []string{"b", "c"}),
			target("b", []string{"a"}, "b.out"),
			target("c", []string{"a"}, "c.out"),
			target("a", nil, "a.out"),
		})

		require.NoError(t, err)
		assert.Equal(t, []string{"a", "b", "c", "d"}, names(ordered))
	})

	t.Run("a reference to a target that does not exist is an error", func(t *testing.T) {
		_, err := orderTargets([]Target{target("a", []string{"nope"})})

		require.Error(t, err)
		assert.Equal(t, `tijolo-build.yml: target a: input ":nope" refers to a target that does not exist`, err.Error())
	})

	t.Run("a reference to a target without outputs is an error", func(t *testing.T) {
		_, err := orderTargets([]Target{target("a", []string{"b"}), target("b", nil)})

		require.Error(t, err)
		assert.Contains(t, err.Error(), `input ":b" refers to a target that declares no outputs`)
	})

	t.Run("a kind without references or outputs is fine, and cannot be referenced", func(t *testing.T) {
		// plainSpec only embeds Base, so it has Base's empty answers.
		type plainSpec struct{ Base }
		kinds["plain"] = kind{newSpec: func() Spec { return &plainSpec{} }}
		t.Cleanup(func() { delete(kinds, "plain") })
		plain := Target{Name: "p", Kind: "plain", Spec: &plainSpec{}}

		ordered, err := orderTargets([]Target{plain, target("a", nil)})
		require.NoError(t, err)
		assert.Equal(t, []string{"p", "a"}, names(ordered))

		_, err = orderTargets([]Target{target("a", []string{"p"}), plain})
		require.Error(t, err)
		assert.Contains(t, err.Error(), `input ":p" refers to a target that declares no outputs`)
	})

	t.Run("cycles are errors that name the cycle", func(t *testing.T) {
		for name, tc := range map[string]struct {
			targets []Target
			want    string
		}{
			"a target using itself": {[]Target{target("a", []string{"a"}, "x")}, "dependency cycle: a -> a"},
			"two targets": {[]Target{target("a", []string{"b"}, "x"), target("b", []string{"a"}, "y")},
				"dependency cycle: a -> b -> a"},
			"a cycle behind a target that is fine": {[]Target{
				target("ok", nil, "z"),
				target("a", []string{"ok", "b"}, "x"),
				target("b", []string{"c"}, "y"),
				target("c", []string{"b"}, "w"),
			}, "dependency cycle: b -> c -> b"},
			"a longer cycle": {[]Target{
				target("a", []string{"b"}, "x"), target("b", []string{"c"}, "y"), target("c", []string{"a"}, "z"),
			}, "dependency cycle: a -> b -> c -> a"},
		} {
			t.Run(name, func(t *testing.T) {
				_, err := orderTargets(tc.targets)

				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.want)
			})
		}
	})
}
