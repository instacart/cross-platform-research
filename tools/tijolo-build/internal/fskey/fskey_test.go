package fskey

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
)

// fileOf is a file of a test filesystem.
func fileOf(data string, mode fs.FileMode) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte(data), Mode: mode}
}

// brokenFS opens its files, and breaks one of them after the first healthy opens
// of it: failOpen is a file that cannot be opened, failStat one that cannot be
// examined, failRead one that cannot be read, failList a directory that cannot be
// listed, and turnedInto one that is another kind of file when it is read (a
// directory put there after it was looked at). KeyFromFile looks at a file once to see
// what it is, and opens it again to read it: brokenFS embeds fs.FS and so is not a
// fs.ReadLinkFS, which makes fs.Lstat fall back to opening the file and uses up one
// of the healthy opens (a Lstat or a ReadLink added to brokenFS would shift them).
type brokenFS struct {
	fs.FS
	failOpen, failStat, failRead, failList, turnedInto string
	turnedMode                                         fs.FileMode
	healthy                                            int
	opens                                              map[string]int
}

func (b *brokenFS) Open(name string) (fs.File, error) {
	if b.opens == nil {
		b.opens = map[string]int{}
	}
	b.opens[name]++
	broken := b.opens[name] > b.healthy
	if name == b.failOpen && broken {
		return nil, errors.New("cannot open")
	}
	f, err := b.FS.Open(name)
	switch {
	case err != nil:
		return f, err
	case broken && (name == b.failRead || name == b.failStat):
		return failingFile{File: f, stat: name == b.failStat}, nil
	case broken && name == b.turnedInto:
		return turnedFile{File: f, mode: b.turnedMode}, nil
	case name == b.failList:
		return failingDir{f}, nil
	}
	return f, nil
}

type failingFile struct {
	fs.File
	stat bool
}

func (f failingFile) Stat() (fs.FileInfo, error) {
	if f.stat {
		return nil, errors.New("cannot stat")
	}
	return f.File.Stat()
}

func (failingFile) Read([]byte) (int, error) { return 0, errors.New("disk error") }

// turnedFile is a file that says it is another kind of file.
type turnedFile struct {
	fs.File
	mode fs.FileMode
}

func (f turnedFile) Stat() (fs.FileInfo, error) {
	info, err := f.File.Stat()
	return modeInfo{FileInfo: info, mode: f.mode}, err
}

type modeInfo struct {
	fs.FileInfo
	mode fs.FileMode
}

func (i modeInfo) Mode() fs.FileMode { return i.mode }

type failingDir struct{ fs.File }

func (failingDir) ReadDir(int) ([]fs.DirEntry, error) { return nil, errors.New("cannot list") }

func TestFskey(t *testing.T) {
	t.Run("KeyFromFile is the sha256 of the bytes, as a file", func(t *testing.T) {
		fsys := fstest.MapFS{"hello.txt": fileOf("hello", 0o644), "empty": fileOf("", 0o644)}

		k, err := KeyFromFile(fsys, "hello.txt")
		require.NoError(t, err)
		assert.Equal(t, "d:100644:2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824", k.String())

		empty, err := KeyFromFile(fsys, "empty")
		require.NoError(t, err)
		assert.Equal(t, "d:100644:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", empty.String())
	})

	t.Run("the same bytes give the same key whatever the name, the place or the other permission bits", func(t *testing.T) {
		fsys := fstest.MapFS{
			"a.txt":       fileOf("same", 0o644),
			"dir/b.dat":   fileOf("same", 0o600),
			"dir/sub/c":   fileOf("same", 0o664),
			"other/stuff": fileOf("same", 0o444),
		}
		want, err := KeyFromFile(fsys, "a.txt")
		require.NoError(t, err)

		for _, name := range []string{"dir/b.dat", "dir/sub/c", "other/stuff"} {
			got, err := KeyFromFile(fsys, name)

			require.NoError(t, err, name)
			assert.Equal(t, want, got, name)
		}
	})

	t.Run("the owner's execute bit makes it an executable, and only that", func(t *testing.T) {
		fsys := fstest.MapFS{
			"plain": fileOf("x", 0o644), "exec": fileOf("x", 0o755), "ownerx": fileOf("x", 0o700),
			"groupx": fileOf("x", 0o611), "otherx": fileOf("x", 0o601),
		}
		for name, want := range map[string]key.Mode{"plain": key.File, "exec": key.Exec, "ownerx": key.Exec, "groupx": key.File, "otherx": key.File} {
			k, err := KeyFromFile(fsys, name)

			require.NoError(t, err, name)
			assert.Equal(t, want, k.Mode, name)
		}
		plain, err := KeyFromFile(fsys, "plain")
		require.NoError(t, err)
		exec, err := KeyFromFile(fsys, "exec")
		require.NoError(t, err)
		assert.Equal(t, plain.Sum, exec.Sum, "the same bytes")
		assert.NotEqual(t, plain, exec, "another key: the mode is part of it")
	})

	t.Run("a changed byte gives another key", func(t *testing.T) {
		fsys := fstest.MapFS{"a": fileOf("one", 0o644), "b": fileOf("onf", 0o644)}

		a, err := KeyFromFile(fsys, "a")
		require.NoError(t, err)
		b, err := KeyFromFile(fsys, "b")
		require.NoError(t, err)

		assert.NotEqual(t, a, b)
	})

	t.Run("a large file is streamed", func(t *testing.T) {
		big := bytes.Repeat([]byte("0123456789abcdef"), 1<<18) // 4 MiB
		fsys := fstest.MapFS{"big": {Data: big, Mode: 0o644}}

		k, err := KeyFromFile(fsys, "big")

		require.NoError(t, err)
		assert.Equal(t, sha256.Sum256(big), k.Sum)
	})

	t.Run("KeyFromFile rejects what is not a regular file", func(t *testing.T) {
		fsys := fstest.MapFS{
			"dir/file": fileOf("x", 0o644),
			"link":     {Data: []byte("dir/file"), Mode: fs.ModeSymlink | 0o777},
			"pipe":     {Mode: fs.ModeNamedPipe | 0o644},
			"linkdir":  {Data: []byte("dir"), Mode: fs.ModeSymlink | 0o777},
		}
		for _, tc := range []struct{ name, want string }{
			{"dir", "dir is not a regular file"},
			{"pipe", "pipe is not a regular file"},
			{"link", "link is a symlink (symlinks are not supported yet)"},
			{"linkdir/file", "linkdir is a symlink (symlinks are not supported yet)"},
			{"missing", "missing"},
			{"dir/missing", "missing"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := KeyFromFile(fsys, tc.name)

				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.want)
			})
		}
	})

	t.Run("KeyFromFile reports a file that cannot be opened, examined or read, or that changed", func(t *testing.T) {
		base := fstest.MapFS{"a": fileOf("x", 0o644)}

		_, err := KeyFromFile(&brokenFS{FS: base, failOpen: "a", healthy: 1}, "a")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot open")

		_, err = KeyFromFile(&brokenFS{FS: base, failStat: "a", healthy: 1}, "a")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot stat")

		_, err = KeyFromFile(&brokenFS{FS: base, turnedInto: "a", turnedMode: fs.ModeDir, healthy: 1}, "a")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "a is not a regular file (it was something else when it was looked at)")

		_, err = KeyFromFile(&brokenFS{FS: base, failRead: "a", healthy: 1}, "a")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "reading a")
		assert.Contains(t, err.Error(), "disk error")
	})

	t.Run("ManifestFromPaths lists the files of the paths, and the files under a directory", func(t *testing.T) {
		fsys := fstest.MapFS{
			"out.txt":      fileOf("one", 0o644),
			"dist/app":     fileOf("two", 0o755),
			"dist/lib/a.o": fileOf("three", 0o644),
			"dist/empty":   {Mode: fs.ModeDir | 0o755},
			"unlisted":     fileOf("nope", 0o644),
		}

		m, err := ManifestFromPaths(fsys, []string{"out.txt", "dist"})

		require.NoError(t, err)
		assert.Len(t, m.Entries, 3, "the empty directory and the unlisted file have no entry")
		for path, want := range map[string]string{"out.txt": "one", "dist/app": "two", "dist/lib/a.o": "three"} {
			k, err := KeyFromFile(fsys, path)
			require.NoError(t, err)
			assert.Equal(t, k, m.Entries[path], path)
			assert.Equal(t, sha256.Sum256([]byte(want)), k.Sum)
		}
		assert.Equal(t, key.Exec, m.Entries["dist/app"].Mode)
	})

	t.Run("the key of the manifest does not depend on the order of the paths", func(t *testing.T) {
		fsys := fstest.MapFS{"a": fileOf("1", 0o644), "d/b": fileOf("2", 0o644), "d/c/e": fileOf("3", 0o644)}

		one, err := ManifestFromPaths(fsys, []string{"a", "d"})
		require.NoError(t, err)
		two, err := ManifestFromPaths(fsys, []string{"d", "a"})
		require.NoError(t, err)
		k1, err := one.Key()
		require.NoError(t, err)
		k2, err := two.Key()
		require.NoError(t, err)

		assert.Equal(t, k1, k2)
		assert.True(t, strings.HasPrefix(k1.String(), "d:040000:"))
	})

	t.Run("the same files give the same manifest key when the paths match, whatever else is in the filesystem", func(t *testing.T) {
		files := map[string]string{"x/a.txt": "alpha", "x/b/c.txt": "gamma"}
		build := func(unrelated string) fs.FS {
			fsys := fstest.MapFS{}
			for path, data := range files {
				fsys[path] = fileOf(data, 0o644)
			}
			fsys["unrelated"] = fileOf(unrelated, 0o644)
			return fsys
		}

		m1, err := ManifestFromPaths(build("one"), []string{"x"})
		require.NoError(t, err)
		m2, err := ManifestFromPaths(build("two"), []string{"x"})
		require.NoError(t, err)

		k1, err := m1.Key()
		require.NoError(t, err)
		k2, err := m2.Key()
		require.NoError(t, err)
		assert.Equal(t, k1, k2)
	})

	t.Run("a changed byte, a changed mode or a renamed file changes the key of the manifest", func(t *testing.T) {
		keyOf := func(fsys fstest.MapFS) key.Key {
			m, err := ManifestFromPaths(fsys, []string{"d"})
			require.NoError(t, err)
			k, err := m.Key()
			require.NoError(t, err)
			return k
		}
		base := keyOf(fstest.MapFS{"d/a": fileOf("one", 0o644)})

		assert.NotEqual(t, base, keyOf(fstest.MapFS{"d/a": fileOf("two", 0o644)}), "content")
		assert.NotEqual(t, base, keyOf(fstest.MapFS{"d/a": fileOf("one", 0o755)}), "executable bit")
		assert.NotEqual(t, base, keyOf(fstest.MapFS{"d/b": fileOf("one", 0o644)}), "name")
		assert.Equal(t, base, keyOf(fstest.MapFS{"d/a": fileOf("one", 0o600)}), "other permission bits do not count")
	})

	t.Run("a path listed inside another listed path adds nothing: the manifest is the same", func(t *testing.T) {
		fsys := fstest.MapFS{"d/a": fileOf("one", 0o644)}

		once, err := ManifestFromPaths(fsys, []string{"d"})
		require.NoError(t, err)
		twice, err := ManifestFromPaths(fsys, []string{"d", "d/a"})
		require.NoError(t, err)

		assert.Equal(t, once, twice)
	})

	t.Run("ManifestFromPaths rejects a symlink or a special file anywhere in what it lists", func(t *testing.T) {
		fsys := fstest.MapFS{
			"ok":       fileOf("x", 0o644),
			"d/file":   fileOf("x", 0o644),
			"d/link":   {Data: []byte("file"), Mode: fs.ModeSymlink | 0o777},
			"p/pipe":   {Mode: fs.ModeNamedPipe | 0o644},
			"rootlink": {Data: []byte("d"), Mode: fs.ModeSymlink | 0o777},
			"ln/real":  fileOf("x", 0o644),
			"under":    {Data: []byte("ln"), Mode: fs.ModeSymlink | 0o777},
		}
		for _, tc := range []struct {
			name  string
			paths []string
			want  string
		}{
			{"a symlink inside a directory", []string{"d"}, "d/link is not a regular file or a directory (symlinks are not supported yet)"},
			{"a special file inside a directory", []string{"p"}, "p/pipe is not a regular file or a directory"},
			{"a listed symlink", []string{"rootlink"}, "rootlink is a symlink (symlinks are not supported yet)"},
			{"a symlink on the way", []string{"under/real"}, "under is a symlink (symlinks are not supported yet)"},
			{"a path that does not exist", []string{"ok", "missing"}, "missing"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := ManifestFromPaths(fsys, tc.paths)

				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.want)
			})
		}
	})

	t.Run("ManifestFromPaths reports a file that cannot be read, and a directory that cannot be listed", func(t *testing.T) {
		base := fstest.MapFS{"d/a": fileOf("x", 0o644), "d/b": fileOf("y", 0o644)}

		_, err := ManifestFromPaths(&brokenFS{FS: base, failRead: "d/b"}, []string{"d"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "disk error")

		_, err = ManifestFromPaths(&brokenFS{FS: base, failList: "d"}, []string{"d"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot list")
	})

	t.Run("it works on a real directory, with real permissions", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "out", "bin"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "out", "bin", "tool"), []byte("#!/bin/sh\n"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "out", "data.txt"), []byte("hello"), 0o644))
		require.NoError(t, os.Chmod(filepath.Join(dir, "out", "bin", "tool"), 0o755)) // not changed by the umask
		require.NoError(t, os.Symlink("data.txt", filepath.Join(dir, "out", "link")))

		_, err := ManifestFromPaths(os.DirFS(dir), []string{"out"})
		require.Error(t, err, "the symlink is rejected")
		assert.Contains(t, err.Error(), "out/link is not a regular file or a directory")

		require.NoError(t, os.Remove(filepath.Join(dir, "out", "link")))
		m, err := ManifestFromPaths(os.DirFS(dir), []string{"out"})

		require.NoError(t, err)
		assert.Equal(t, key.Exec, m.Entries["out/bin/tool"].Mode)
		assert.Equal(t, key.File, m.Entries["out/data.txt"].Mode)
		assert.Equal(t, "d:100644:2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824", m.Entries["out/data.txt"].String())

		require.NoError(t, os.Symlink("out", filepath.Join(dir, "outlink")))
		_, err = ManifestFromPaths(os.DirFS(dir), []string{"outlink"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "outlink is a symlink")
	})
}
