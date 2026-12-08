//go:build !notest

package engine

import (
	"errors"
	"testing"

	"github.com/instacart/go-merrors/merrors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestArgs(t *testing.T) {
	t.Run("parseArgs", func(t *testing.T) {
		t.Run("no arguments build every target", func(t *testing.T) {
			cmd, err := parseArgs(nil)

			require.NoError(t, err)
			assert.Equal(t, command{name: "build"}, cmd)
		})

		t.Run("build with and without targets", func(t *testing.T) {
			cmd, err := parseArgs([]string{"build"})
			require.NoError(t, err)
			assert.Equal(t, command{name: "build"}, cmd)

			cmd, err = parseArgs([]string{"build", ":a", ":b-2"})
			require.NoError(t, err)
			assert.Equal(t, command{name: "build", targets: []string{"a", "b-2"}}, cmd)
		})

		t.Run("help in its three spellings", func(t *testing.T) {
			for _, arg := range []string{"help", "-h", "--help"} {
				cmd, err := parseArgs([]string{arg})
				require.NoError(t, err, arg)
				assert.Equal(t, "help", cmd.name, arg)
			}
		})

		t.Run("help takes no arguments", func(t *testing.T) {
			_, err := parseArgs([]string{"help", "build"})

			require.Error(t, err)
			assert.Contains(t, err.Error(), `help takes no arguments, got "build"`)
		})

		t.Run("mistakes are usage errors that say what is wrong", func(t *testing.T) {
			for name, tc := range map[string]struct {
				args []string
				want string
			}{
				"a target without the colon":   {[]string{"build", "copy"}, `"copy" is not a target: targets are written :copy`},
				"a target with a bad name":     {[]string{"build", ":a/b"}, `":a/b" is not a target: targets are written :name`},
				"an empty target":              {[]string{"build", ":"}, `":" is not a target`},
				"an option":                    {[]string{"build", "--fast"}, `unknown option "--fast"`},
				"an unknown command":           {[]string{"frobnicate"}, `unknown command "frobnicate"`},
				"a target in place of command": {[]string{":a"}, `unknown command ":a" (did you mean: tj build :a)`},
			} {
				t.Run(name, func(t *testing.T) {
					_, err := parseArgs(tc.args)

					require.Error(t, err)
					assert.Contains(t, err.Error(), tc.want)
					var usageErr *usageError
					assert.True(t, errors.As(err, &usageErr), "it is a usage error")
					assert.NoError(t, merrors.CheckErrorType(usageErr))
				})
			}
		})
	})

	t.Run("selectTargets", func(t *testing.T) {
		// c uses b, b uses a; d is on its own. They are in the order they run in.
		target := func(name string, uses ...string) Target {
			inputs := make([]string, len(uses))
			for i, u := range uses {
				inputs[i] = ":" + u
			}
			return Target{Name: name, Kind: "exec", Spec: &execSpec{Command: "true", Inputs: inputs, Outputs: []string{"o"}}}
		}
		cfg := Config{Targets: []Target{target("a"), target("d"), target("b", "a"), target("c", "b")}}
		names := func(targets []Target) []string {
			var out []string
			for _, t := range targets {
				out = append(out, t.Name)
			}
			return out
		}

		t.Run("no names select every target", func(t *testing.T) {
			selected, err := selectTargets(cfg, nil)

			require.NoError(t, err)
			assert.Equal(t, []string{"a", "d", "b", "c"}, names(selected))
		})

		t.Run("a target is selected with the targets it uses, in the order they run in", func(t *testing.T) {
			selected, err := selectTargets(cfg, []string{"c"})

			require.NoError(t, err)
			assert.Equal(t, []string{"a", "b", "c"}, names(selected))
		})

		t.Run("several names, repeated or overlapping, select each target once", func(t *testing.T) {
			selected, err := selectTargets(cfg, []string{"d", "b", "d", "a"})

			require.NoError(t, err)
			assert.Equal(t, []string{"a", "d", "b"}, names(selected))
		})

		t.Run("an unknown target is a usage error that lists the targets", func(t *testing.T) {
			_, err := selectTargets(cfg, []string{"a", "nope"})

			require.Error(t, err)
			assert.Contains(t, err.Error(), `no target ":nope" in tijolo-build.yml (targets: :a, :d, :b, :c)`)
			var usageErr *usageError
			assert.True(t, errors.As(err, &usageErr))
		})
	})
}
