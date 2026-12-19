package engine

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	. "github.com/instacart/go-testsetup/testsetup"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
)

func TestAction(t *testing.T) {
	dir := Let(t, func(t *testing.T) string { return t.TempDir() })
	put := func(t *testing.T, name, content string, perm os.FileMode) {
		t.Helper()
		path := filepath.Join(dir(), filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), perm))
		require.NoError(t, os.Chmod(path, perm))
	}

	t.Run("worktreeKey of a directory with no files is the key of the empty fileset", func(t *testing.T) {
		RunSetup(t)
		require.NoError(t, os.MkdirAll(filepath.Join(dir(), "empty", "deeper"), 0o755))
		want, err := manifest.Manifest{}.Key()
		require.NoError(t, err)

		got, err := worktreeKey(dir())

		require.NoError(t, err)
		assert.Equal(t, want, got)
	})

	t.Run("worktreeKey changes with a path, the content of a file and its executable bit, and only with those", func(t *testing.T) {
		RunSetup(t)
		put(t, "a/f", "one", 0o644)
		base, err := worktreeKey(dir())
		require.NoError(t, err)

		again, err := worktreeKey(dir())
		require.NoError(t, err)
		assert.Equal(t, base, again)

		put(t, "a/f", "one", 0o640) // permission bits other than the owner's execute bit
		same, err := worktreeKey(dir())
		require.NoError(t, err)
		assert.Equal(t, base, same)

		put(t, "a/f", "two", 0o644)
		content, err := worktreeKey(dir())
		require.NoError(t, err)
		assert.NotEqual(t, base, content)

		put(t, "a/f", "one", 0o755)
		exec, err := worktreeKey(dir())
		require.NoError(t, err)
		assert.NotEqual(t, base, exec)

		require.NoError(t, os.Remove(filepath.Join(dir(), "a", "f")))
		put(t, "a/g", "one", 0o644)
		renamed, err := worktreeKey(dir())
		require.NoError(t, err)
		assert.NotEqual(t, base, renamed)
	})

	t.Run("worktreeKey reports a directory that cannot be read", func(t *testing.T) {
		RunSetup(t)

		missing := filepath.Join(dir(), "missing")

		_, err := worktreeKey(missing)

		assert.ErrorContains(t, err, "cannot list the files in "+missing)
		assert.ErrorIs(t, err, fs.ErrNotExist)
	})

	t.Run("worktreeKey reports a file that a fileset cannot hold", func(t *testing.T) {
		RunSetup(t)
		put(t, `a\b`, "x", 0o644)

		_, err := worktreeKey(dir())

		assert.ErrorContains(t, err, "the path has a backslash")
	})

	t.Run("worktreeKey reports a symlink", func(t *testing.T) {
		RunSetup(t)
		put(t, "f", "x", 0o644)
		require.NoError(t, os.Symlink("f", filepath.Join(dir(), "link")))

		_, err := worktreeKey(dir())

		assert.ErrorContains(t, err, "link is a symlink")
	})

	t.Run("actionKeyOf is the same for the same worktree and changes with each part of the action", func(t *testing.T) {
		RunSetup(t)
		put(t, "f", "x", 0o644)
		target := Target{Name: "t", Kind: "exec"}
		spec := &execSpec{Command: "cp f g", Outputs: []string{"g"}}
		env := []string{"A=1"}
		key := func(target Target, spec *execSpec, env []string) string {
			a, err := actionKeyOf(dir(), target, spec, env)
			require.NoError(t, err)
			return a.String()
		}
		base := key(target, spec, env)

		assert.Equal(t, base, key(target, spec, env))
		assert.Equal(t, base, key(Target{Name: "other", Kind: "exec"}, spec, env), "the name of the target is not part of the action")
		assert.NotEqual(t, base, key(target, &execSpec{Command: "cp f h", Outputs: []string{"g"}}, env))
		assert.NotEqual(t, base, key(target, &execSpec{Command: "cp f g", Outputs: []string{"h"}}, env))
		assert.NotEqual(t, base, key(target, spec, []string{"A=2"}))
		put(t, "f", "y", 0o644)
		assert.NotEqual(t, base, key(target, spec, env))
	})

	t.Run("actionKeyOf reports a worktree that cannot be keyed", func(t *testing.T) {
		RunSetup(t)

		missing := filepath.Join(dir(), "missing")

		_, err := actionKeyOf(missing, Target{Kind: "exec"}, &execSpec{}, nil)

		assert.ErrorContains(t, err, "cannot list the files in "+missing)
	})
}
