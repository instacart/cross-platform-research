//go:build !notest

package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	. "github.com/instacart/go-testsetup/testsetup"
)

func TestFileset(t *testing.T) {
	project := Let(t, func(t *testing.T) string { return t.TempDir() })
	tempDir := Let(t, func(t *testing.T) string { return t.TempDir() })
	// run makes the manifest of a fileset target over the project, and returns
	// the paths in it.
	run := func(t *testing.T, spec *filesetSpec) ([]string, error) {
		t.Helper()
		spec.Base = Base{Name: "f", Kind: "fileset"}
		m, err := inRunDirKey(context.Background(), Options{Dir: project(), TempDir: tempDir()},
			Target{Name: "f", Kind: "fileset", Spec: spec})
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

	t.Run("a pattern is the files it matches, at any depth", func(t *testing.T) {
		RunSetup(t)
		put(t, "go.mod")
		put(t, "cmd/tj/main.go")
		put(t, "internal/engine/engine.go")
		put(t, "internal/engine/deep/more/x.go")
		put(t, "internal/engine/notes.md")

		paths, err := run(t, &filesetSpec{Include: []string{"internal/**/*.go", "cmd/*/main.go"}})

		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"cmd/tj/main.go", "internal/engine/engine.go", "internal/engine/deep/more/x.go"}, paths)
	})

	t.Run("a file that two entries give is in the set once", func(t *testing.T) {
		RunSetup(t)
		put(t, "a/x.go")
		put(t, "a/y.go")
		put(t, "b/z.go")

		paths, err := run(t, &filesetSpec{Include: []string{"a/*.go", "**/x.go", "a/y.go", "b"}})

		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"a/x.go", "a/y.go", "b/z.go"}, paths)
	})

	t.Run("a directory and a pattern that reach the same file give it once", func(t *testing.T) {
		RunSetup(t)
		put(t, "a/x.go")
		put(t, "a/y.txt")

		paths, err := run(t, &filesetSpec{Include: []string{"a", "a/*.go"}})

		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"a/x.go", "a/y.txt"}, paths)
	})

	t.Run("a pattern does not match the files in tj-out or in a .git directory", func(t *testing.T) {
		RunSetup(t)
		put(t, "main.go")
		put(t, "tj-out/build/gen.go")
		put(t, ".git/hooks/x.go")
		put(t, "third_party/lib/.git/hooks/y.go")
		put(t, "third_party/lib/lib.go")

		paths, err := run(t, &filesetSpec{Include: []string{"**/*.go"}})

		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"main.go", "third_party/lib/lib.go"}, paths)
	})

	t.Run("a pattern that matches no file is an error", func(t *testing.T) {
		RunSetup(t)
		put(t, "main.go")

		_, err := run(t, &filesetSpec{Include: []string{"**/*.rs"}})

		require.Error(t, err)
		assert.ErrorContains(t, err, "target f: cannot collect its files")
		assert.ErrorContains(t, err, `include entry "**/*.rs" matches no file of the project`)
	})

	t.Run("a pattern that is not valid is an error", func(t *testing.T) {
		RunSetup(t)

		_, err := run(t, &filesetSpec{Include: []string{"a[b"}})

		require.Error(t, err)
		assert.ErrorContains(t, err, `include entry "a[b"`)
	})

	t.Run("exclude leaves out the files its patterns match", func(t *testing.T) {
		RunSetup(t)
		put(t, "cmd/tj/main.go")
		put(t, "cmd/tj/main_test.go")
		put(t, "internal/store/store.go")
		put(t, "internal/store/store_test.go")

		paths, err := run(t, &filesetSpec{Include: []string{"cmd", "internal"}, Exclude: []string{"**/*_test.go"}})

		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"cmd/tj/main.go", "internal/store/store.go"}, paths)
	})

	t.Run("exclude of a directory leaves out all that is in it, for the files of a pattern", func(t *testing.T) {
		RunSetup(t)
		put(t, "cmd/tj/main.go")
		put(t, "internal/store/store.go")
		put(t, "internal/store/deep/more.go")
		put(t, "internal/engine/engine.go")

		paths, err := run(t, &filesetSpec{Include: []string{"**/*.go"}, Exclude: []string{"internal/store"}})

		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"cmd/tj/main.go", "internal/engine/engine.go"}, paths)
	})

	t.Run("exclude of everything that include names leaves an empty set", func(t *testing.T) {
		RunSetup(t)
		put(t, "a/x.go")

		paths, err := run(t, &filesetSpec{Include: []string{"a"}, Exclude: []string{"a/x.go"}})

		require.NoError(t, err)
		assert.Empty(t, paths)
	})

	t.Run("a path in include that is not in the project is an error", func(t *testing.T) {
		RunSetup(t)

		_, err := run(t, &filesetSpec{Include: []string{"missing"}})

		require.Error(t, err)
		assert.ErrorContains(t, err, "target f: cannot collect its files")
		assert.ErrorContains(t, err, "include entry missing does not exist in the project")
	})
}
