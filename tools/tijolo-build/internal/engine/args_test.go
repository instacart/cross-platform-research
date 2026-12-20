//go:build !notest

package engine

import (
	"bytes"
	"errors"
	"strings"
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

		t.Run("list, and list takes no arguments", func(t *testing.T) {
			cmd, err := parseArgs([]string{"list"})
			require.NoError(t, err)
			assert.Equal(t, command{name: "list"}, cmd)

			_, err = parseArgs([]string{"list", ":a"})
			require.Error(t, err)
			assert.Contains(t, err.Error(), `list takes no arguments, got ":a"`)
		})

		t.Run("resolve takes exactly one label, written like the targets of build", func(t *testing.T) {
			for _, arg := range []string{":a", ".:a", "./:a"} {
				t.Run(arg, func(t *testing.T) {
					cmd, err := parseArgs([]string{"resolve", arg})

					require.NoError(t, err)
					assert.Equal(t, command{name: "resolve", targets: []string{"a"}}, cmd)
				})
			}

			for _, tc := range []struct {
				args []string
				want string
			}{
				{[]string{"resolve"}, "resolve takes exactly one label, like :app or :app:/bin/app"},
				{[]string{"resolve", ":a", ":b"}, "resolve takes exactly one label, like :app or :app:/bin/app"},
				{[]string{"resolve", "--keep"}, `unknown option "--keep"`},
				{[]string{"resolve", "a"}, "not a label: a target is written :a"},
				{[]string{"resolve", ":a:files"}, `":a:files" refers to a part of the outputs of a target, which is not supported yet`},
				{[]string{"resolve", ":a:files:/x"}, "not supported yet"},
				{[]string{"resolve", ":a:/x:/y"}, "not supported yet"},
				{[]string{"resolve", "./sub:a:/x"}, "refers to a target in another directory"},
			} {
				t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
					_, err := parseArgs(tc.args)

					var usageErr *usageError
					require.ErrorAs(t, err, &usageErr)
					assert.Contains(t, err.Error(), tc.want)
				})
			}
		})

		t.Run("resolve takes a file of the outputs as :target:/path", func(t *testing.T) {
			for arg, want := range map[string]command{
				":a:/f":        {name: "resolve", targets: []string{"a"}, file: "f"},
				".:a:/d/f.txt": {name: "resolve", targets: []string{"a"}, file: "d/f.txt"},
				"./:a:/d/f":    {name: "resolve", targets: []string{"a"}, file: "d/f"},
			} {
				t.Run(arg, func(t *testing.T) {
					cmd, err := parseArgs([]string{"resolve", arg})

					require.NoError(t, err)
					assert.Equal(t, want, cmd)
				})
			}
		})

		t.Run("--keep is an option of build, in any position among the targets", func(t *testing.T) {
			cmd, err := parseArgs([]string{"build", ":a", "--keep", ":b"})
			require.NoError(t, err)
			assert.Equal(t, command{name: "build", targets: []string{"a", "b"}, keep: true}, cmd)

			cmd, err = parseArgs([]string{"build", "--keep"})
			require.NoError(t, err)
			assert.Equal(t, command{name: "build", keep: true}, cmd)

			_, err = parseArgs([]string{"list", "--keep"})
			require.Error(t, err)
		})

		t.Run("--check-determinism is an option of build, and not of the other commands, and it does not go with --no-cache", func(t *testing.T) {
			cmd, err := parseArgs([]string{"build", "--check-determinism", ":a"})
			require.NoError(t, err)
			assert.Equal(t, command{name: "build", targets: []string{"a"}, checkDeterminism: true}, cmd)

			_, err = parseArgs([]string{"resolve", "--check-determinism"})
			assert.ErrorContains(t, err, `unknown option "--check-determinism"`)

			_, err = parseArgs([]string{"build", "--no-cache", "--check-determinism"})
			assert.ErrorContains(t, err, "--no-cache and --check-determinism cannot be used together")
			var usage *usageError
			assert.ErrorAs(t, err, &usage)
		})

		t.Run("what the cache does with the actions follows the options", func(t *testing.T) {
			assert.Equal(t, useActions, command{}.actions())
			assert.Equal(t, skipActions, command{noCache: true}.actions())
			assert.Equal(t, checkActions, command{checkDeterminism: true}.actions())
		})

		t.Run("--no-cache is an option of build, and not of the other commands", func(t *testing.T) {
			cmd, err := parseArgs([]string{"build", "--no-cache", ":a", "--keep"})
			require.NoError(t, err)
			assert.Equal(t, command{name: "build", targets: []string{"a"}, keep: true, noCache: true}, cmd)

			_, err = parseArgs([]string{"resolve", "--no-cache"})
			assert.ErrorContains(t, err, `unknown option "--no-cache"`)
			_, err = parseArgs([]string{"list", "--no-cache"})
			assert.ErrorContains(t, err, "list takes no arguments")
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

		t.Run("a target typed loosely is read like the canonical one", func(t *testing.T) {
			for _, arg := range []string{":a", ".:a", "./:a", "./.:a"} {
				t.Run(arg, func(t *testing.T) {
					cmd, err := parseArgs([]string{"build", arg})

					require.NoError(t, err)
					assert.Equal(t, []string{"a"}, cmd.targets)
				})
			}
		})

		t.Run("mistakes are usage errors that say what is wrong", func(t *testing.T) {
			for name, tc := range map[string]struct {
				args []string
				want string
			}{
				"a target without the colon":   {[]string{"build", "copy"}, "not a label: a target is written :copy\nin label \"copy\""},
				"a target with a bad name":     {[]string{"build", ":a/b"}, "\"a/b\" is a name and a name cannot contain /\nin label \":a/b\""},
				"a path in the label":          {[]string{"build", ":a:/x"}, `":a:/x" refers to a part of the outputs of a target, which is not supported yet; use :a for all of them`},
				"a fileset in the label":       {[]string{"build", ":a:files"}, `":a:files" refers to a part of the outputs of a target, which is not supported yet; use :a`},
				"a directory in the label":     {[]string{"build", "./sub:a"}, `"./sub:a" refers to a target in another directory, which is not supported yet`},
				"an empty target":              {[]string{"build", ":"}, "segment 1 is empty (empty segments are not supported yet)\nin label \":\""},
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

	t.Run("listTargets", func(t *testing.T) {
		t.Run("writes a line for each target with what it uses and produces", func(t *testing.T) {
			var out bytes.Buffer
			listTargets(&out, []Target{
				{Name: "lib", Kind: "exec", Spec: &execSpec{Command: "true", Outputs: []string{"a.txt", "b.txt"}}},
				{Name: "app", Kind: "exec", Spec: &execSpec{Command: "true", Inputs: []string{"src", ":lib", ":gen"}, Outputs: []string{"app"}}},
				{Name: "check", Kind: "exec", Spec: &execSpec{Command: "true"}},
			})

			assert.Equal(t, ":lib  exec  outputs a.txt, b.txt\n:app  exec  uses :lib, :gen  outputs app\n:check  exec\n", out.String())
		})
	})
}
