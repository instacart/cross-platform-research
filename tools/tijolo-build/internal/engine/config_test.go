//go:build !notest

package engine

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	. "github.com/instacart/go-testsetup/testsetup"
)

func TestConfig(t *testing.T) {
	dir := Let(t, func(t *testing.T) string { return t.TempDir() })
	write := func(t *testing.T, content string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir(), "tijolo-build.yml"), []byte(content), 0o644))
	}

	t.Run("reads the targets in the order of the file", func(t *testing.T) {
		RunSetup(t)
		write(t, "targets:\n  - {name: zebra, kind: exec, command: a}\n  - {name: apple, kind: exec, command: b}\n")

		cfg, err := loadConfig(dir())

		require.NoError(t, err)
		assert.Equal(t, []Target{{"zebra", "exec", "a"}, {"apple", "exec", "b"}}, cfg.Targets)
	})

	t.Run("problems are errors that say what is wrong", func(t *testing.T) {
		for name, tc := range map[string]struct{ content, want string }{
			"invalid yaml":         {"targets: [", "cannot read tijolo-build.yml"},
			"no targets":           {"targets: []\n", "needs a targets list with at least one target"},
			"targets is a mapping": {"targets: {a: {kind: exec}}\n", "cannot read tijolo-build.yml"},
			"no name":              {"targets:\n  - {kind: exec, command: x}\n", "target 1 has no name"},
			"no kind":              {"targets:\n  - {name: a, command: x}\n", "target a has no kind"},
			"unknown kind":         {"targets:\n  - {name: a, kind: bogus}\n", `target a has unknown kind "bogus"`},
			"exec without command": {"targets:\n  - {name: a, kind: exec}\n", "target a is of kind exec and needs a command"},
		} {
			t.Run(name, func(t *testing.T) {
				RunSetup(t)
				write(t, tc.content)

				_, err := loadConfig(dir())

				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.want)
			})
		}
	})

	t.Run("a missing file is an error", func(t *testing.T) {
		RunSetup(t)

		_, err := loadConfig(dir())

		require.Error(t, err)
		assert.Contains(t, err.Error(), "no tijolo-build.yml in "+dir())
	})
}
