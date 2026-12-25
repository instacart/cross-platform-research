//go:build !notest

package engine

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	. "github.com/instacart/go-testsetup/testsetup"
)

func TestFileset(t *testing.T) {
	project := Let(t, func(t *testing.T) string { return t.TempDir() })
	tempDir := Let(t, func(t *testing.T) string { return t.TempDir() })
	// run checks a fileset target, as reading the configuration does, makes its
	// manifest over the project and returns the paths in it.
	run := func(t *testing.T, spec *filesetSpec) ([]string, error) {
		t.Helper()
		spec.Base = Base{Name: "f", Kind: "fileset"}
		target := Target{Name: "f", Kind: "fileset", Spec: spec}
		require.NoError(t, prepareFileset(target))
		m, err := inRunDirKey(context.Background(), Options{Dir: project(), TempDir: tempDir()}, target)
		var paths []string
		for p := range m.Entries {
			paths = append(paths, p)
		}
		return paths, err
	}
	put := func(t *testing.T, name string) {
		t.Helper()
		path := filepath.Join(project(), filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(name), 0o644))
	}

	t.Run("the files of the paths in include, and nothing else", func(t *testing.T) {
		RunSetup(t)
		put(t, "go.mod")
		put(t, "cmd/tj/main.go")
		put(t, "cmd/tj/main_test.go")
		put(t, "docs/notes.md")

		paths, err := run(t, &filesetSpec{Include: []string{"cmd", "go.mod"}})

		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"go.mod", "cmd/tj/main.go", "cmd/tj/main_test.go"}, paths)
	})

	t.Run("a pattern is the files it matches, and exclude leaves files and directories out", func(t *testing.T) {
		RunSetup(t)
		put(t, "main.go")
		put(t, "cmd/tj/main.go")
		put(t, "cmd/tj/main_test.go")
		put(t, "internal/store/store.go")
		put(t, "internal/engine/engine.go")
		put(t, "tj-out/build/gen.go")
		put(t, ".git/hooks/x.go")

		paths, err := run(t, &filesetSpec{Include: []string{"**/*.go"}, Exclude: []string{"**/*_test.go", "internal/store"}})

		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"main.go", "cmd/tj/main.go", "internal/engine/engine.go"}, paths, "not the files of tj-out and .git either")
	})

	t.Run("a directory and a pattern that reach the same file give it once", func(t *testing.T) {
		RunSetup(t)
		put(t, "a/x.go")
		put(t, "a/y.txt")

		paths, err := run(t, &filesetSpec{Include: []string{"a", "a/*.go"}})

		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"a/x.go", "a/y.txt"}, paths)
	})

	t.Run("a pattern that matches no file, and an exclude that takes all, give an empty set", func(t *testing.T) {
		RunSetup(t)
		put(t, "a/x.go")

		none, err := run(t, &filesetSpec{Include: []string{"**/*.rs"}})
		require.NoError(t, err)
		allOut, err := run(t, &filesetSpec{Include: []string{"a"}, Exclude: []string{"a/x.go"}})
		require.NoError(t, err)

		assert.Empty(t, none)
		assert.Empty(t, allOut)
	})

	t.Run("a path in a .git or a tj-out, at any depth, is left out as well, even when include names the one in .git", func(t *testing.T) {
		RunSetup(t)
		put(t, ".git/hooks/x.go")
		put(t, "tj-out/build/gen.go")
		put(t, "lib/tj-out/z.go")
		put(t, "lib/.git/y.go")
		put(t, "lib/keep.go")

		paths, err := run(t, &filesetSpec{Include: []string{".git/hooks/x.go", "**/*.go"}})

		require.NoError(t, err)
		assert.Equal(t, []string{"lib/keep.go"}, paths)
	})

	t.Run("a path in include that is not in the project is an error", func(t *testing.T) {
		RunSetup(t)

		_, err := run(t, &filesetSpec{Include: []string{"missing"}})

		require.Error(t, err)
		assert.ErrorContains(t, err, "target f: cannot collect its files")
		assert.ErrorContains(t, err, "include entry missing does not exist in the project")
	})

	t.Run("a path that goes through a symlink is an error", func(t *testing.T) {
		RunSetup(t)
		put(t, "real/x.go")
		if err := os.Symlink("real", filepath.Join(project(), "link")); err != nil {
			t.Skipf("this system cannot make a symlink: %v", err)
		}

		_, err := run(t, &filesetSpec{Include: []string{"link/x.go"}})

		require.Error(t, err)
		assert.ErrorContains(t, err, "target f: cannot collect its files")
		assert.ErrorContains(t, err, "link is a symlink")
	})

	t.Run("a file that cannot be kept is an error", func(t *testing.T) {
		RunSetup(t)
		if runtime.GOOS == "windows" {
			t.Skip("a backslash is a separator there, so the file cannot be made")
		}
		put(t, `a\b`)

		_, err := run(t, &filesetSpec{Include: []string{"*"}})

		require.Error(t, err)
		assert.ErrorContains(t, err, "target f: cannot collect its files")
		assert.ErrorContains(t, err, "cannot make the key of the manifest")
	})

	t.Run("a fileset that was not prepared is an error, not an empty set", func(t *testing.T) {
		RunSetup(t)
		put(t, "a.go")
		target := Target{Name: "f", Kind: "fileset", Spec: &filesetSpec{Base: Base{Name: "f", Kind: "fileset"}, Include: []string{"a.go"}}}

		_, err := inRunDirKey(context.Background(), Options{Dir: project(), TempDir: tempDir()}, target)

		require.Error(t, err)
		assert.ErrorContains(t, err, "target f: the fileset was not prepared")
	})
}
