package store

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRemoveAll(t *testing.T) {
	// readOnlyTree makes root/a/b/file, with the directories a and b read-only, as
	// a tree of shared files can be.
	readOnlyTree := func(t *testing.T) string {
		t.Helper()
		root := filepath.Join(t.TempDir(), "tree")
		t.Cleanup(func() { _ = RemoveAll(root) }) // the directory of the test cannot remove it otherwise
		require.NoError(t, os.MkdirAll(filepath.Join(root, "a", "b"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "a", "b", "file"), []byte("x"), 0o444))
		require.NoError(t, os.Chmod(filepath.Join(root, "a", "b"), 0o555))
		require.NoError(t, os.Chmod(filepath.Join(root, "a"), 0o555))
		return root
	}

	t.Run("a tree with read-only directories is removed", func(t *testing.T) {
		root := readOnlyTree(t)
		if os.Geteuid() != 0 { // root removes anything
			require.Error(t, os.RemoveAll(root), "os.RemoveAll cannot")
		}

		require.NoError(t, RemoveAll(root))

		assert.NoFileExists(t, root)
	})

	t.Run("a tree with directories that the owner cannot read or enter is removed", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "tree")
		t.Cleanup(func() { _ = RemoveAll(root) })
		for name, mode := range map[string]fs.FileMode{"write-only": 0o300, "none": 0o000, "read-only": 0o400} {
			require.NoError(t, os.MkdirAll(filepath.Join(root, name, "sub"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(root, name, "sub", "file"), []byte("x"), 0o644))
			require.NoError(t, os.Chmod(filepath.Join(root, name, "sub"), mode))
			require.NoError(t, os.Chmod(filepath.Join(root, name), mode))
		}
		if os.Geteuid() != 0 { // root removes anything
			require.Error(t, os.RemoveAll(root), "os.RemoveAll cannot")
		}

		require.NoError(t, RemoveAll(root))

		assert.NoFileExists(t, root)
	})

	t.Run("a tree that is not read-only is removed", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "tree")
		require.NoError(t, os.MkdirAll(filepath.Join(root, "a"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "a", "file"), []byte("x"), 0o644))

		require.NoError(t, RemoveAll(root))

		assert.NoFileExists(t, root)
	})

	t.Run("a failure that is not about permission is returned as it is", func(t *testing.T) {
		// A name that is too long is an error of the file system, not of a mode.
		err := RemoveAll(filepath.Join(t.TempDir(), strings.Repeat("a", 300)))

		require.ErrorIs(t, err, syscall.ENAMETOOLONG)
	})

	t.Run("a file is removed, and a path that is not there is not an error", func(t *testing.T) {
		name := filepath.Join(t.TempDir(), "file")
		require.NoError(t, os.WriteFile(name, []byte("x"), 0o644))

		require.NoError(t, RemoveAll(name))
		require.NoError(t, RemoveAll(name))

		assert.NoFileExists(t, name)
	})

	t.Run("only the directories that lack some permission of the owner are changed", func(t *testing.T) {
		tree := filepath.Join(t.TempDir(), "tree")
		require.NoError(t, os.MkdirAll(filepath.Join(tree, "private"), 0o700))
		require.NoError(t, os.MkdirAll(filepath.Join(tree, "shared", "ro"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(tree, "shared", "file"), []byte("x"), 0o444))
		require.NoError(t, os.Chmod(filepath.Join(tree, "shared", "ro"), 0o555))
		require.NoError(t, os.Mkdir(filepath.Join(tree, "group"), 0o755))
		require.NoError(t, os.Chmod(filepath.Join(tree, "group"), 0o555|fs.ModeSetgid))
		info, err := os.Stat(filepath.Join(tree, "group"))
		require.NoError(t, err)
		if info.Mode()&fs.ModeSetgid == 0 {
			t.Skip("setgid cannot be set here: the user is not in the group of the directory")
		}
		require.NoError(t, os.Mkdir(filepath.Join(tree, "none"), 0o755))
		require.NoError(t, os.Chmod(filepath.Join(tree, "none"), 0o000))
		require.NoError(t, os.Chmod(tree, 0o500))

		allowOwnerAccess(tree)

		modes := map[string]fs.FileMode{}
		for _, path := range []string{"", "private", "shared", "group", "none", filepath.Join("shared", "ro"), filepath.Join("shared", "file")} {
			info, err := os.Stat(filepath.Join(tree, path))
			require.NoError(t, err)
			modes[path] = info.Mode() & modeBits
		}
		assert.Equal(t, map[string]fs.FileMode{
			"":                              0o700, // 0500 and the owner's write
			"private":                       0o700,
			"none":                          0o700, // 0000 and the owner's read, write and search
			"shared":                        0o755,
			"group":                         0o755 | fs.ModeSetgid, // the setgid bit stays
			filepath.Join("shared", "ro"):   0o755,                 // 0555 and the owner's write
			filepath.Join("shared", "file"): 0o444,
		}, modes)
	})
}
