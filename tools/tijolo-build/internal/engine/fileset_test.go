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

	t.Run("a path in include that is not in the project is an error", func(t *testing.T) {
		RunSetup(t)

		_, err := run(t, &filesetSpec{Include: []string{"missing"}})

		require.Error(t, err)
		assert.ErrorContains(t, err, "target f: cannot collect its files")
		assert.ErrorContains(t, err, "input missing does not exist in the project")
	})
}
