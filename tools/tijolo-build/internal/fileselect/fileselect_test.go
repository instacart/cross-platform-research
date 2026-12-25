package fileselect

import (
	"errors"
	"io/fs"
	"path"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/instacart/go-merrors/merrors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tree is a project of a few files.
func tree(names ...string) fstest.MapFS {
	m := fstest.MapFS{}
	for _, n := range names {
		m[n] = &fstest.MapFile{Data: []byte(n)}
	}
	return m
}

// parse makes the entries, which must be valid.
func parse(t *testing.T, texts ...string) []Entry {
	t.Helper()
	var entries []Entry
	for _, text := range texts {
		e, err := Parse(text)
		require.NoError(t, err, text)
		entries = append(entries, e)
	}
	return entries
}

func TestFileselect(t *testing.T) {
	t.Run("Parse", func(t *testing.T) {
		t.Run("a path is plain, and a pattern is not", func(t *testing.T) {
			plain, err := Parse("cmd/tj/main.go")
			require.NoError(t, err)
			pattern, err := Parse("cmd/**/*.go")
			require.NoError(t, err)

			assert.True(t, plain.plain)
			assert.False(t, pattern.plain)
			assert.Equal(t, "cmd/**/*.go", pattern.String())
			assert.Equal(t, []string{"cmd", "**", "*.go"}, pattern.names)
		})

		t.Run("what is not a pattern of the tree is an error", func(t *testing.T) {
			for name, text := range map[string]string{
				"the root":           ".",
				"an absolute path":   "/a",
				"a parent":           "../a",
				"an empty name":      "a//b",
				"an unclosed set":    "a/[b",
				"a slash inside {}":  "a/{b/c,d}",
				"a slash inside []":  "a/[b/c]d",
				"an empty entry":     "",
				"a trailing slash":   "a/",
				"an unclosed choice": "a/{b,c",
				"an unmatched }":     "a}/b",
				"an unclosed range":  "[a-",
			} {
				t.Run(name, func(t *testing.T) {
					_, err := Parse(text)

					require.Error(t, err)
				})
			}
		})

		t.Run("a / inside {} or [] is reported with the group", func(t *testing.T) {
			for text, group := range map[string]string{"a/{b/c,d}": "{}", "a/[b/c]d": "[]", "{a,[b/c]}": "[]", "[{/}]": "[]", "{a,{b}/c}": "{}"} {
				t.Run(text, func(t *testing.T) {
					_, err := Parse(text)

					require.Error(t, err)
					assert.Contains(t, err.Error(), "has a / inside "+group)
				})
			}
		})

		t.Run("a / next to a group, or after an escape, is a separator", func(t *testing.T) {
			for _, text := range []string{"a/[bc]/d", "{a,b}/{c,d}", "[a[b]/c", "{a,{b,c}}/d", `a\{b/c`, `a\[b/c`, "a]/b"} {
				t.Run(text, func(t *testing.T) {
					entry, err := Parse(text)

					require.NoError(t, err)
					assert.Equal(t, text, entry.String())
				})
			}
		})
	})

	t.Run("MustParse", func(t *testing.T) {
		t.Run("it is the entry that Parse gives", func(t *testing.T) {
			want, err := Parse("a/**/*.go")
			require.NoError(t, err)

			assert.Equal(t, want, MustParse("a/**/*.go"))
		})

		t.Run("it panics on an entry that is not valid", func(t *testing.T) {
			assert.Panics(t, func() { MustParse("a/[b") })
		})
	})

	t.Run("Select", func(t *testing.T) {
		t.Run("a file system that cannot tell a symlink is an error", func(t *testing.T) {
			_, err := Select(struct{ fs.FS }{tree("a.go")}, parse(t, "*.go"), nil)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "fs.ReadLinkFS")
		})

		sel := func(t *testing.T, fsys fs.FS, include []string, exclude ...string) ([]string, error) {
			t.Helper()
			return Select(fsys, parse(t, include...), parse(t, exclude...))
		}

		t.Run("a plain file is that file, and a plain directory is all that is in it", func(t *testing.T) {
			fsys := tree("go.mod", "cmd/tj/main.go", "cmd/tj/main_test.go", "docs/notes.md")

			got, err := sel(t, fsys, []string{"go.mod", "cmd"})

			require.NoError(t, err)
			assert.Equal(t, []string{"cmd/tj/main.go", "cmd/tj/main_test.go", "go.mod"}, got)
		})

		t.Run("a pattern is the files it matches, at any depth when it says **", func(t *testing.T) {
			fsys := tree("main.go", "a/x.go", "a/b/y.go", "a/b/c/z.go", "a/b/notes.md", "b/w.go")

			cases := map[string][]string{
				"**/*.go":      {"a/b/c/z.go", "a/b/y.go", "a/x.go", "b/w.go", "main.go"},
				"**/**/*.go":   {"a/b/c/z.go", "a/b/y.go", "a/x.go", "b/w.go", "main.go"},
				"a/**/*.go":    {"a/b/c/z.go", "a/b/y.go", "a/x.go"},
				"a/*/*.go":     {"a/b/y.go"},
				"*.go":         {"main.go"},
				"a/**":         {"a/b/c/z.go", "a/b/notes.md", "a/b/y.go", "a/x.go"},
				"a/b/**/z.go":  {"a/b/c/z.go"},
				"{a,b}/*.go":   {"a/x.go", "b/w.go"},
				"a/[xy].go":    {"a/x.go"},
				"a/?.go":       {"a/x.go"},
				"**":           {"a/b/c/z.go", "a/b/notes.md", "a/b/y.go", "a/x.go", "b/w.go", "main.go"},
				"a/**/b/**/*z": nil,
			}
			for pattern, want := range cases {
				t.Run(pattern, func(t *testing.T) {
					got, err := sel(t, fsys, []string{pattern})

					require.NoError(t, err)
					assert.Equal(t, want, got)
				})
			}
		})

		t.Run("a pattern that matches a directory takes everything in it", func(t *testing.T) {
			fsys := tree("src/a/x.go", "src/a/y.txt", "src/b/z.go")

			got, err := sel(t, fsys, []string{"src/a*"})

			require.NoError(t, err)
			assert.Equal(t, []string{"src/a/x.go", "src/a/y.txt"}, got)
		})

		t.Run("a file that two entries reach is in once", func(t *testing.T) {
			fsys := tree("a/x.go", "a/y.txt")

			got, err := sel(t, fsys, []string{"a", "a/*.go", "**/x.go", "a/x.go"})

			require.NoError(t, err)
			assert.Equal(t, []string{"a/x.go", "a/y.txt"}, got)
		})

		t.Run("exclude leaves out the files it matches, and the directories with all that is in them", func(t *testing.T) {
			fsys := tree("cmd/tj/main.go", "cmd/tj/main_test.go", "internal/store/store.go", "internal/store/testdata/a.txt", "internal/engine/engine.go")

			cases := map[string][]string{
				"**/*_test.go":    {"cmd/tj/main.go", "internal/engine/engine.go", "internal/store/store.go", "internal/store/testdata/a.txt"},
				"internal/store":  {"cmd/tj/main.go", "cmd/tj/main_test.go", "internal/engine/engine.go"},
				"**/testdata":     {"cmd/tj/main.go", "cmd/tj/main_test.go", "internal/engine/engine.go", "internal/store/store.go"},
				"internal/*/*.go": {"cmd/tj/main.go", "cmd/tj/main_test.go", "internal/store/testdata/a.txt"},
				"cmd/tj/main.go":  {"cmd/tj/main_test.go", "internal/engine/engine.go", "internal/store/store.go", "internal/store/testdata/a.txt"},
			}
			for exclude, want := range cases {
				t.Run(exclude, func(t *testing.T) {
					got, err := sel(t, fsys, []string{"cmd", "internal"}, exclude)

					require.NoError(t, err)
					assert.Equal(t, want, got)
				})
			}
		})

		t.Run("no include entry selects nothing, and reads nothing", func(t *testing.T) {
			counting := &reads{MapFS: tree("a/x.go")}

			got, err := Select(counting, nil, nil)

			require.NoError(t, err)
			assert.Empty(t, got)
			assert.Empty(t, counting.dirs)
		})

		t.Run("an exclude that takes the whole tree leaves nothing", func(t *testing.T) {
			got, err := sel(t, tree("a/x.go"), []string{"a"}, "**")

			require.NoError(t, err)
			assert.Empty(t, got)
		})

		t.Run("a pattern that matches nothing is fine, a plain path that is not there is an error", func(t *testing.T) {
			fsys := tree("a/x.go")

			got, err := sel(t, fsys, []string{"**/*.rs", "a/*.go"})
			require.NoError(t, err)
			assert.Equal(t, []string{"a/x.go"}, got)

			_, err = sel(t, fsys, []string{"a", "missing/file.go"})
			var notFound *NotFoundError
			require.True(t, errors.As(err, &notFound))
			assert.Equal(t, "missing/file.go", notFound.Entry)
			assert.Equal(t, "missing/file.go does not exist", err.Error())
			assert.NoError(t, merrors.CheckErrorType(notFound))
		})

		t.Run("a plain path that exclude leaves out is still there", func(t *testing.T) {
			got, err := sel(t, tree("a/x.go"), []string{"a/x.go"}, "a/x.go")

			require.NoError(t, err)
			assert.Empty(t, got)
		})

		t.Run("an exclude entry with ** in it leaves out a name at any depth", func(t *testing.T) {
			fsys := tree("main.go", ".git/hooks/x.go", "lib/.git/y.go", "tj-out/build/gen.go", "lib/tj-out/z.go")

			got, err := sel(t, fsys, []string{"**/*.go"}, "**/.git", "tj-out")

			require.NoError(t, err)
			assert.Equal(t, []string{"lib/tj-out/z.go", "main.go"}, got)
		})

		t.Run("a plain path that exclude leaves out is not looked for", func(t *testing.T) {
			fsys := tree("a/x.go", "a/b/y.go")
			cases := []struct {
				name, include, exclude string
				want                   []string
			}{
				{"the path itself", "a/x.go", "a/x.go", nil},
				{"a directory above it", "a/b/gone.go", "a/b", nil},
				{"a path next to it", "a/x.go", "a/b", []string{"a/x.go"}},
			}
			for _, c := range cases {
				t.Run(c.name, func(t *testing.T) {
					got, err := sel(t, fsys, []string{c.include}, c.exclude)

					require.NoError(t, err)
					assert.Equal(t, c.want, got)
				})
			}
		})

		t.Run("a symlink is not entered, and one that an entry matches is a file of the result", func(t *testing.T) {
			fsys := tree("real/x.go", "a/y.go")
			fsys["link"] = &fstest.MapFile{Mode: fs.ModeSymlink, Data: []byte("real")}
			fsys["a/y2.go"] = &fstest.MapFile{Mode: fs.ModeSymlink, Data: []byte("y.go")}

			everywhere, err := sel(t, fsys, []string{"**/*.go", "link"})
			require.NoError(t, err)
			assert.Equal(t, []string{"a/y.go", "a/y2.go", "link", "real/x.go"}, everywhere, "the files below link are not read through it")

			inDir, err := sel(t, fsys, []string{"a/y2.go"}, "a/y.go")
			require.NoError(t, err)
			assert.Equal(t, []string{"a/y2.go"}, inDir)

			left, err := sel(t, fsys, []string{"a"}, "a/y2.go")
			require.NoError(t, err)
			assert.Equal(t, []string{"a/y.go"}, left)
		})

		t.Run("a path with no pattern that goes through a symlink or a file is an error", func(t *testing.T) {
			fsys := tree("real/x.go", "a/y.go")
			fsys["link"] = &fstest.MapFile{Mode: fs.ModeSymlink, Data: []byte("real")}

			_, err := sel(t, fsys, []string{"link/x.go"})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "link is a symlink")

			_, err = sel(t, fsys, []string{"a/y.go/z"})
			var notFound *NotFoundError
			require.True(t, errors.As(err, &notFound))
			assert.Equal(t, "a/y.go/z", notFound.Entry)
		})

		t.Run("a path that exclude leaves out is still missing when its parent is not in the tree", func(t *testing.T) {
			_, err := Select(tree("x.go"), parse(t, "a/b/gone.go"), parse(t, "a/b"))

			var notFound *NotFoundError
			require.True(t, errors.As(err, &notFound))
			assert.Equal(t, "a/b/gone.go", notFound.Entry)
		})

		t.Run("a path that cannot be looked up is an error", func(t *testing.T) {
			_, err := Select(unlookable{tree("a/x.go")}, parse(t, "a/x.go"), nil)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "disk trouble")
		})

		t.Run("a directory that cannot be read is an error, at the top or below", func(t *testing.T) {
			for dir, entry := range map[string]string{".": "*", "a/b": "a"} {
				t.Run(dir, func(t *testing.T) {
					_, err := Select(unreadable{MapFS: tree("a/b/x.go"), dir: dir}, parse(t, entry), nil)

					require.Error(t, err)
					assert.Contains(t, err.Error(), "disk trouble")
				})
			}
		})

		t.Run("only the directories an entry can still match in are read", func(t *testing.T) {
			counting := &reads{MapFS: tree("internal/store/a.go", "internal/store/deep/b.go", "internal/engine/c.go", "cmd/d.go", "docs/e.md")}

			got, err := Select(counting, parse(t, "internal/store/**/*.go"), nil)

			require.NoError(t, err)
			assert.Equal(t, []string{"internal/store/a.go", "internal/store/deep/b.go"}, got)
			assert.ElementsMatch(t, []string{"internal/store", "internal/store/deep"}, counting.dirs, "the names before the first pattern are looked up, not read")
		})

		t.Run("a name that the listing has is not looked up", func(t *testing.T) {
			counting := &lstats{MapFS: tree("a/x.go", "a/y.go")}

			got, err := Select(counting, parse(t, "a/*.go", "a/x.go"), nil)

			require.NoError(t, err)
			assert.Equal(t, []string{"a/x.go", "a/y.go"}, got)
			assert.NotContains(t, counting.names, "a/x.go", "a is read, and its listing has x.go")
		})

		t.Run("a name that the listing lacks is looked up, and is not found when it is not there", func(t *testing.T) {
			counting := &lstats{MapFS: tree("a/x.go")}

			_, err := Select(counting, parse(t, "a/*.go", "a/zz.go"), nil)

			var notFound *NotFoundError
			require.True(t, errors.As(err, &notFound))
			assert.Equal(t, "a/zz.go", notFound.Entry)
			assert.Contains(t, counting.names, "a/zz.go")
			assert.NotContains(t, counting.names, "a/x.go")
		})

		t.Run("a name that cannot be looked up is an error", func(t *testing.T) {
			_, err := Select(unlookable{tree("a/x.go")}, parse(t, "a/*.go", "a/zz.go"), nil)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "disk trouble")
		})

		t.Run("two names that differ only by case are fine when the directory has both", func(t *testing.T) {
			got, err := Select(tree("a/README", "a/readme"), parse(t, "a/*", "a/README"), nil)

			require.NoError(t, err)
			assert.Equal(t, []string{"a/README", "a/readme"}, got)
		})

		t.Run("a name that is found but is not in the listing, whatever the case, is an error", func(t *testing.T) {
			_, err := Select(hiding{MapFS: tree("a/x.go", "a/y.go"), name: "y.go"}, parse(t, "a/*.md", "a/y.go"), nil)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "a/y.go is found by the file system but is not in the listing of a")
		})

		t.Run("on a file system that ignores case", func(t *testing.T) {
			fsys := ignoringCase{MapFS: tree("cmd/main.go")}

			t.Run("a name is matched as the file system matches it when nothing is read", func(t *testing.T) {
				got, err := Select(fsys, parse(t, "CMD/main.go"), nil)

				require.NoError(t, err)
				assert.Equal(t, []string{"CMD/main.go"}, got)
			})

			t.Run("with more than one such name the error is the one of the first, whatever the order", func(t *testing.T) {
				both := ignoringCase{MapFS: tree("cmd/main.go", "pkg/x.go")}

				for range 20 {
					_, err := Select(both, parse(t, "PKG/x.go", "CMD/main.go", "**/*.md"), nil)

					require.Error(t, err)
					assert.Contains(t, err.Error(), "CMD is spelled cmd on disk")
				}
			})

			t.Run("a name that the read directory has with other case is an error", func(t *testing.T) {
				_, err := Select(fsys, parse(t, "CMD/main.go", "**/*.md"), nil)

				require.Error(t, err)
				assert.Contains(t, err.Error(), "CMD is spelled cmd on disk: this file system ignores case, so write the path as the disk has it, or rename the path on the disk")
			})

			t.Run("the name is the one that was asked for, whichever name Lstat gives back", func(t *testing.T) {
				_, err := Select(ignoringCase{MapFS: tree("cmd/main.go"), onDisk: true}, parse(t, "CMD/main.go", "**/*.md"), nil)

				require.Error(t, err)
				assert.Contains(t, err.Error(), "CMD is spelled cmd on disk")
			})
		})

		t.Run("a path with no pattern reads no directory but the ones under it", func(t *testing.T) {
			counting := &reads{MapFS: tree("cmd/tj/main.go", "cmd/tj/other.go", "cmd/x/y.go", "docs/e.md")}

			got, err := Select(counting, parse(t, "cmd/tj/main.go", "docs"), nil)

			require.NoError(t, err)
			assert.Equal(t, []string{"cmd/tj/main.go", "docs/e.md"}, got)
			assert.Equal(t, []string{"docs"}, counting.dirs, "only the directory that is taken whole is read")
		})

		t.Run("a path with no pattern that is missing is an error where the tree stops, when the directory is read and when it is not", func(t *testing.T) {
			fsys := tree("a/x.go", "b/y.go")

			for name, include := range map[string][]string{
				"looked up":                {"a/missing.go"},
				"looked up, the first one": {"zz", "a/gone.go"},
				"read":                     {"**/*.go", "a/gone.go"},
				"missing at the top":       {"nothing/here.go"},
			} {
				t.Run(name, func(t *testing.T) {
					_, err := sel(t, fsys, include)

					var notFound *NotFoundError
					require.True(t, errors.As(err, &notFound))
				})
			}

			_, err := sel(t, fsys, []string{"zz", "yy"})
			var notFound *NotFoundError
			require.True(t, errors.As(err, &notFound))
			assert.Equal(t, "zz", notFound.Entry, "the first one that is missing, in the order given")
		})
	})
}

// unlookable is a file system where nothing can be looked up.
type unlookable struct{ fs.FS }

func (unlookable) Lstat(string) (fs.FileInfo, error) { return nil, errors.New("disk trouble") }

func (unlookable) ReadLink(string) (string, error) { return "", errors.New("disk trouble") }

// unreadable is a file system where the directory dir cannot be read.
type unreadable struct {
	fstest.MapFS
	dir string
}

func (u unreadable) ReadDir(name string) ([]fs.DirEntry, error) {
	if name == u.dir {
		return nil, errors.New("disk trouble")
	}
	return fs.ReadDir(u.MapFS, name)
}

// reads is a file system that remembers the directories that were read.
type reads struct {
	fstest.MapFS
	dirs []string
}

func (r *reads) ReadDir(name string) ([]fs.DirEntry, error) {
	r.dirs = append(r.dirs, name)
	return fs.ReadDir(r.MapFS, name)
}

// lstats is a file system that remembers the names that were looked up.
type lstats struct {
	fstest.MapFS
	names []string
}

func (l *lstats) Lstat(name string) (fs.FileInfo, error) {
	l.names = append(l.names, name)
	return l.MapFS.Lstat(name)
}

// ignoringCase is a file system that finds a name whatever its case, as macOS
// does, and says the name that was asked for, as os.Lstat does.
type ignoringCase struct {
	fstest.MapFS
	// onDisk is whether Lstat says the name on disk, not the name that was asked for.
	onDisk bool
}

func (i ignoringCase) Lstat(name string) (fs.FileInfo, error) {
	for p := range i.MapFS {
		if len(p) >= len(name) && strings.EqualFold(p[:len(name)], name) && (len(p) == len(name) || p[len(name)] == '/') {
			info, err := i.MapFS.Lstat(p[:len(name)])
			if i.onDisk {
				return info, err
			}
			return asked{info, name}, err
		}
	}
	return nil, fs.ErrNotExist
}

type asked struct {
	fs.FileInfo
	name string
}

func (a asked) Name() string { return path.Base(a.name) }

// hiding is a file system that does not list one name, though it finds it.
type hiding struct {
	fstest.MapFS
	name string
}

func (h hiding) ReadDir(dir string) ([]fs.DirEntry, error) {
	all, err := fs.ReadDir(h.MapFS, dir)
	var listed []fs.DirEntry
	for _, e := range all {
		if e.Name() != h.name {
			listed = append(listed, e)
		}
	}
	return listed, err
}
