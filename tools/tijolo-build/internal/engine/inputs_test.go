package engine

import (
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	. "github.com/instacart/go-testsetup/testsetup"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/store"
)

// noManifestStore is a store that cannot keep a manifest.
type noManifestStore struct{ store.Store }

func (s noManifestStore) Put(k key.Key, r io.Reader) error {
	if k.Mode.IsFileset() {
		return errors.New("disk trouble")
	}
	return s.Store.Put(k, r)
}

func TestAddInputs(t *testing.T) {
	project := Let(t, func(t *testing.T) string { return t.TempDir() })
	files := Let(t, func(t *testing.T) store.Store { return store.NewFiles(filepath.Join(t.TempDir(), "store")) })
	// made is the outputs of the targets that ran before, as the engine keeps them.
	made := Let(t, func(t *testing.T) map[string]manifest.Manifest { return map[string]manifest.Manifest{} })
	// blob reads the blob of k from the store.
	blob := func(t *testing.T, k key.Key) string {
		t.Helper()
		r, err := files().Open(k)
		require.NoError(t, err)
		defer r.Close()
		data, err := io.ReadAll(r)
		require.NoError(t, err)
		return string(data)
	}
	// put makes the file name under root, with the mode.
	put := func(t *testing.T, root, name, content string, mode os.FileMode) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), mode))
		require.NoError(t, os.Chmod(path, mode)) // WriteFile applies the umask
	}
	out := func(name string) string { return filepath.Join(project(), outDir, name) }

	t.Run("the files of a file and of a directory, with a key each, are in the store", func(t *testing.T) {
		RunSetup(t)
		put(t, project(), "top.txt", "top", 0o644)
		put(t, project(), "src/a.txt", "A", 0o644)
		put(t, project(), "src/sub/tool", "T", 0o755)

		m, _, err := addInputs(files(), project(), []string{"top.txt", "src"}, made())

		require.NoError(t, err)
		tool := plainFile("T")
		tool.Mode = key.Exec
		assert.Equal(t, map[string]key.Key{"top.txt": plainFile("top"), "src/a.txt": plainFile("A"), "src/sub/tool": tool}, m.Entries)
		assert.Equal(t, "top", blob(t, plainFile("top")))
		assert.Equal(t, "T", blob(t, tool))
	})

	t.Run("the manifest is in the store, under its key", func(t *testing.T) {
		RunSetup(t)
		put(t, project(), "a.txt", "A", 0o644)

		m, mk, err := addInputs(files(), project(), []string{"a.txt"}, made())

		require.NoError(t, err)
		want, err := m.Key()
		require.NoError(t, err)
		assert.Equal(t, want, mk)
		stored, err := manifest.Decode([]byte(blob(t, mk)))
		require.NoError(t, err)
		assert.Equal(t, m, stored)
	})

	t.Run("the outputs of another target come in at their own relative paths, from what the run kept", func(t *testing.T) {
		RunSetup(t)
		put(t, project(), "src.txt", "S", 0o644)
		made()["gen"] = manifest.Manifest{Entries: map[string]key.Key{"a.txt": plainFile("A"), "sub/b.txt": plainFile("B")}}
		put(t, out("gen"), "a.txt", "left in tj-out by someone", 0o644)

		m, _, err := addInputs(files(), project(), []string{"src.txt", ":gen"}, made())

		require.NoError(t, err)
		assert.Equal(t, map[string]key.Key{"src.txt": plainFile("S"), "a.txt": plainFile("A"), "sub/b.txt": plainFile("B")}, m.Entries)
		has, err := files().Has(plainFile("left in tj-out by someone"))
		require.NoError(t, err)
		assert.False(t, has, "tj-out is not read")
	})

	t.Run("a directory with no files brings nothing", func(t *testing.T) {
		RunSetup(t)
		require.NoError(t, os.MkdirAll(filepath.Join(project(), "src", "empty"), 0o755))
		made()["dep"] = manifest.Manifest{}
		put(t, project(), "src/full/f", "x", 0o644)

		m, _, err := addInputs(files(), project(), []string{"src", ":dep"}, made())

		require.NoError(t, err)
		assert.Equal(t, map[string]key.Key{"src/full/f": plainFile("x")}, m.Entries)
	})

	t.Run("no inputs, or inputs with no files, are a manifest of no files", func(t *testing.T) {
		for name, inputs := range map[string][]string{"no inputs": nil, "a directory with no files": {"src"}} {
			t.Run(name, func(t *testing.T) {
				RunSetup(t)
				require.NoError(t, os.MkdirAll(filepath.Join(project(), "src"), 0o755))

				m, _, err := addInputs(files(), project(), inputs, made())

				require.NoError(t, err)
				assert.Empty(t, m.Entries)
			})
		}
	})

	t.Run("an input that is not in the project is an error", func(t *testing.T) {
		RunSetup(t)

		_, _, err := addInputs(files(), project(), []string{"missing"}, made())

		assert.ErrorContains(t, err, "input missing does not exist in the project")
	})

	t.Run("collect leaves out a file and a directory that skip names, with what is in the directory", func(t *testing.T) {
		RunSetup(t)
		put(t, project(), "src/keep.txt", "K", 0o644)
		put(t, project(), "src/drop.txt", "D", 0o644)
		put(t, project(), "src/dir/inner.txt", "I", 0o644)
		put(t, project(), "other/file.txt", "O", 0o644)
		skip := func(path string) bool { return path == "src/drop.txt" || path == "src/dir" }

		m, _, err := collect(files(), project(), []string{"src", "other"}, made(), skip)

		require.NoError(t, err)
		assert.Len(t, m.Entries, 2)
		assert.Contains(t, m.Entries, "src/keep.txt")
		assert.Contains(t, m.Entries, "other/file.txt")
	})

	t.Run("the outputs of a target that did not run before are an error", func(t *testing.T) {
		RunSetup(t)

		_, _, err := addInputs(files(), project(), []string{":gen"}, made())

		assert.ErrorContains(t, err, "input :gen")
		assert.ErrorContains(t, err, "the outputs of target gen are not known: it did not run before")
	})

	t.Run("a file that two paths of the project reach is in once", func(t *testing.T) {
		RunSetup(t)
		put(t, project(), "src/x.txt", "3", 0o644)
		put(t, project(), "src/y.txt", "4", 0o644)

		m, _, err := addInputs(files(), project(), []string{"src/x.txt", "src", "src/y.txt"}, made())

		require.NoError(t, err)
		assert.Equal(t, []string{"src/x.txt", "src/y.txt"}, slices.Sorted(maps.Keys(m.Entries)))
		assert.Equal(t, plainFile("3"), m.Entries["src/x.txt"])
	})

	t.Run("a path that two targets provide is an error, even for the same file", func(t *testing.T) {
		RunSetup(t)
		made()["one"] = manifest.Manifest{Entries: map[string]key.Key{"x.txt": plainFile("1")}}
		made()["two"] = manifest.Manifest{Entries: map[string]key.Key{"x.txt": plainFile("2")}}

		_, _, err := addInputs(files(), project(), []string{":one", ":two"}, made())

		assert.ErrorContains(t, err, "x.txt is given twice")
		assert.ErrorContains(t, err, "by input :one and by input :two")
		assert.ErrorContains(t, err, "input :two")
	})

	t.Run("a path that a target and the project both provide is an error, in either order", func(t *testing.T) {
		RunSetup(t)
		put(t, project(), "x.txt", "3", 0o644)
		made()["one"] = manifest.Manifest{Entries: map[string]key.Key{"x.txt": plainFile("3")}}

		_, _, targetFirst := addInputs(files(), project(), []string{":one", "x.txt"}, made())
		_, _, projectFirst := addInputs(files(), project(), []string{"x.txt", ":one"}, made())

		assert.ErrorContains(t, targetFirst, "by input :one and by input x.txt")
		assert.ErrorContains(t, projectFirst, "by input x.txt and by input :one")
	})

	t.Run("a path that is a file in one input and a directory in another is an error", func(t *testing.T) {
		RunSetup(t)
		put(t, project(), "a", "file", 0o644)
		made()["gen"] = manifest.Manifest{Entries: map[string]key.Key{"a/b": plainFile("inside")}}

		_, _, err := addInputs(files(), project(), []string{"a", ":gen"}, made())

		assert.ErrorContains(t, err, "cannot make the key of its inputs")
	})

	t.Run("something that cannot be read is an error naming it", func(t *testing.T) {
		RunSetup(t)
		if os.Geteuid() == 0 {
			t.Skip("permissions do not apply to root")
		}
		put(t, project(), "locked/x", "x", 0o644)
		put(t, project(), "secret", "x", 0o644)
		put(t, project(), "tree/inner/y", "y", 0o644)
		require.NoError(t, os.Chmod(filepath.Join(project(), "secret"), 0))
		require.NoError(t, os.Chmod(filepath.Join(project(), "locked"), 0))
		require.NoError(t, os.Chmod(filepath.Join(project(), "tree", "inner"), 0))
		t.Cleanup(func() {
			_ = os.Chmod(filepath.Join(project(), "locked"), 0o755)
			_ = os.Chmod(filepath.Join(project(), "tree", "inner"), 0o755)
		})

		_, _, dir := addInputs(files(), project(), []string{"locked/x"}, made())
		_, _, file := addInputs(files(), project(), []string{"secret"}, made())
		_, _, walk := addInputs(files(), project(), []string{"tree"}, made())

		for _, err := range []error{dir, file, walk} {
			require.ErrorIs(t, err, fs.ErrPermission)
		}
		assert.ErrorContains(t, dir, "input locked/x")
		assert.ErrorContains(t, file, "secret")
		assert.ErrorContains(t, walk, "input tree")
	})

	t.Run("a link, or a file that is not a regular file, is an error", func(t *testing.T) {
		RunSetup(t)
		put(t, project(), "src/f", "x", 0o644)
		require.NoError(t, syscall.Mkfifo(filepath.Join(project(), "src", "pipe"), 0o644))
		require.NoError(t, os.Symlink("src", filepath.Join(project(), "link")))

		_, _, pipe := addInputs(files(), project(), []string{"src"}, made())
		_, _, link := addInputs(files(), project(), []string{"link"}, made())

		assert.ErrorContains(t, pipe, "src/pipe is not a regular file or a directory")
		assert.ErrorContains(t, link, "link is a symlink")
	})

	t.Run("a file that a manifest cannot hold is an error", func(t *testing.T) {
		RunSetup(t)
		put(t, project(), `a\b`, "x", 0o644)

		_, _, err := addInputs(files(), project(), []string{`a\b`}, made())

		assert.ErrorContains(t, err, "cannot make the key of its inputs")
		assert.ErrorContains(t, err, "the path has a backslash")
	})

	t.Run("a store that cannot keep the manifest is an error", func(t *testing.T) {
		ModifyLet(t, files, func(t *testing.T, super func() store.Store) store.Store { return noManifestStore{super()} })
		RunSetup(t)
		put(t, project(), "a.txt", "A", 0o644)

		_, _, err := addInputs(files(), project(), []string{"a.txt"}, made())

		assert.ErrorContains(t, err, "cannot keep the manifest of its inputs")
		assert.ErrorContains(t, err, "disk trouble")
	})
}
