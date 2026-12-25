//go:build !notest

package archive

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"testing"

	. "github.com/instacart/go-testsetup/testsetup"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/store"
)

// member is one entry of a test archive.
type member struct {
	name string
	// typeflag is the type of the entry: a regular file when it is zero.
	typeflag byte
	mode     int64
	body     string
	link     string
	// pax are the records of a global header.
	pax map[string]string
}

// tarGz is the bytes of a gzip-compressed tar archive of the members.
func tarGz(t *testing.T, members ...member) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, m := range members {
		typeflag := m.typeflag
		if typeflag == 0 {
			typeflag = tar.TypeReg
		}
		mode := m.mode
		if mode == 0 {
			mode = 0o644
		}
		hdr := &tar.Header{Name: m.name, Typeflag: typeflag, Mode: mode, Linkname: m.link}
		if typeflag == tar.TypeXGlobalHeader {
			// Only the records may be set in a global header.
			hdr = &tar.Header{Typeflag: typeflag, PAXRecords: m.pax}
		}
		if typeflag == tar.TypeReg {
			hdr.Size = int64(len(m.body))
		}
		require.NoError(t, tw.WriteHeader(hdr))
		if typeflag == tar.TypeReg {
			_, err := tw.Write([]byte(m.body))
			require.NoError(t, err)
		}
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	return buf.Bytes()
}

// content is what the store has for k.
func content(t *testing.T, s store.Store, k key.Key) string {
	t.Helper()
	r, err := s.Open(k)
	require.NoError(t, err)
	defer r.Close()
	b, err := io.ReadAll(r)
	require.NoError(t, err)
	return string(b)
}

// failingStore is a store that cannot be written to.
type failingStore struct{ store.Store }

func (failingStore) Put(key.Key, io.Reader) error { return errors.New("disk trouble") }

// cancelling is a store that cancels a context when it has kept a blob.
type cancelling struct {
	store.Store
	cancel context.CancelFunc
}

func (c cancelling) Put(k key.Key, r io.Reader) error {
	err := c.Store.Put(k, r)
	c.cancel()
	return err
}

func TestArchive(t *testing.T) {
	t.Run("ExtractTarGz", func(t *testing.T) {
		t.Run("the files are in the store, by path, with their modes", func(t *testing.T) {
			RunSetup(t)
			s := store.NewFiles(t.TempDir())
			data := tarGz(t,
				member{name: "go/", typeflag: tar.TypeDir, mode: 0o755},
				member{name: "go/VERSION", body: "go1.27.4\n"},
				member{name: "go/bin/go", mode: 0o755, body: "#!binary"},
				member{name: "./go/src/main.go", body: "package main"},
			)

			m, err := ExtractTarGz(context.Background(), bytes.NewReader(data), s, t.TempDir())

			require.NoError(t, err)
			require.Len(t, m.Entries, 3)
			assert.Equal(t, "go1.27.4\n", content(t, s, m.Entries["go/VERSION"]))
			assert.Equal(t, "#!binary", content(t, s, m.Entries["go/bin/go"]))
			assert.Equal(t, "package main", content(t, s, m.Entries["go/src/main.go"]), "a ./ in front of the name is dropped")
			assert.True(t, m.Entries["go/bin/go"].Mode.IsExecutable())
			assert.False(t, m.Entries["go/VERSION"].Mode.IsExecutable())
		})

		t.Run("a global header and a directory are skipped, and an empty archive has no files", func(t *testing.T) {
			RunSetup(t)
			data := tarGz(t, member{name: "pax_global_header", typeflag: tar.TypeXGlobalHeader, pax: map[string]string{"comment": "abc"}}, member{name: "empty/", typeflag: tar.TypeDir})

			m, err := ExtractTarGz(context.Background(), bytes.NewReader(data), store.NewFiles(t.TempDir()), t.TempDir())

			require.NoError(t, err)
			assert.Empty(t, m.Entries)
		})

		t.Run("two files with the same bytes have the same key", func(t *testing.T) {
			RunSetup(t)
			m, err := ExtractTarGz(context.Background(), bytes.NewReader(tarGz(t, member{name: "a", body: "same"}, member{name: "b", body: "same"})), store.NewFiles(t.TempDir()), t.TempDir())

			require.NoError(t, err)
			assert.Equal(t, m.Entries["a"], m.Entries["b"])
		})

		t.Run("the directory it reads in is removed", func(t *testing.T) {
			RunSetup(t)
			tmp := t.TempDir()

			_, err := ExtractTarGz(context.Background(), bytes.NewReader(tarGz(t, member{name: "a", body: "x"})), store.NewFiles(t.TempDir()), tmp)

			require.NoError(t, err)
			left, err := readDirNames(tmp)
			require.NoError(t, err)
			assert.Empty(t, left)
		})

		t.Run("an entry that is not a file or a directory is an error", func(t *testing.T) {
			for name, m := range map[string]member{
				"a symlink":   {name: "link", typeflag: tar.TypeSymlink, link: "target"},
				"a hard link": {name: "link", typeflag: tar.TypeLink, link: "target"},
				"a pipe":      {name: "link", typeflag: tar.TypeFifo},
			} {
				t.Run(name, func(t *testing.T) {
					RunSetup(t)
					_, err := ExtractTarGz(context.Background(), bytes.NewReader(tarGz(t, member{name: "ok", body: "x"}, m)), store.NewFiles(t.TempDir()), t.TempDir())

					require.Error(t, err)
					assert.ErrorContains(t, err, `entry "link" is not a regular file or a directory`)
				})
			}
		})

		t.Run("a path that is not relative and clean is an error", func(t *testing.T) {
			for _, name := range []string{"../x", "/abs/x", "a/../../x", "."} {
				t.Run(name, func(t *testing.T) {
					RunSetup(t)
					_, err := ExtractTarGz(context.Background(), bytes.NewReader(tarGz(t, member{name: name, body: "x"})), store.NewFiles(t.TempDir()), t.TempDir())

					require.Error(t, err)
					assert.ErrorContains(t, err, "has a path that is not relative and clean")
				})
			}
		})

		t.Run("a path twice is an error, and so is a path that is a file and a directory", func(t *testing.T) {
			RunSetup(t)
			s := store.NewFiles(t.TempDir())

			_, err := ExtractTarGz(context.Background(), bytes.NewReader(tarGz(t, member{name: "a", body: "1"}, member{name: "./a", body: "2"})), s, t.TempDir())
			require.Error(t, err)
			assert.ErrorContains(t, err, `entry "a" is in the archive twice`)

			_, err = ExtractTarGz(context.Background(), bytes.NewReader(tarGz(t, member{name: "a", body: "1"}, member{name: "a/b", body: "2"})), s, t.TempDir())
			require.Error(t, err)
			assert.ErrorContains(t, err, "do not make a manifest")
		})

		t.Run("bytes that are not an archive are an error", func(t *testing.T) {
			RunSetup(t)
			s := store.NewFiles(t.TempDir())

			_, err := ExtractTarGz(context.Background(), bytes.NewReader([]byte("not gzip at all")), s, t.TempDir())
			require.Error(t, err)
			assert.ErrorContains(t, err, "the archive is not gzip")

			var plain bytes.Buffer
			gz := gzip.NewWriter(&plain)
			_, err = gz.Write(bytes.Repeat([]byte("x"), 1024))
			require.NoError(t, err)
			require.NoError(t, gz.Close())
			_, err = ExtractTarGz(context.Background(), &plain, s, t.TempDir())
			require.Error(t, err)
			assert.ErrorContains(t, err, "cannot read the archive")
		})

		t.Run("an archive that stops in the middle of a file is an error", func(t *testing.T) {
			RunSetup(t)
			full := tarGz(t, member{name: "big", body: string(bytes.Repeat([]byte("0123456789"), 5000))})
			var cut bytes.Buffer
			gz := gzip.NewWriter(&cut)
			raw, err := gzip.NewReader(bytes.NewReader(full))
			require.NoError(t, err)
			all, err := io.ReadAll(raw)
			require.NoError(t, err)
			_, err = gz.Write(all[:2000])
			require.NoError(t, err)
			require.NoError(t, gz.Close())

			_, err = ExtractTarGz(context.Background(), &cut, store.NewFiles(t.TempDir()), t.TempDir())

			require.Error(t, err)
			assert.ErrorContains(t, err, `entry "big"`)
			assert.ErrorContains(t, err, "cannot read its bytes")
		})

		t.Run("a cancelled context stops it before the next entry", func(t *testing.T) {
			RunSetup(t)
			ctx, cancel := context.WithCancel(context.Background())
			s := store.NewFiles(t.TempDir())
			data := tarGz(t, member{name: "a", body: "1"}, member{name: "b", body: "2"})

			_, err := ExtractTarGz(ctx, bytes.NewReader(data), cancelling{s, cancel}, t.TempDir())

			require.Error(t, err)
			assert.ErrorIs(t, err, context.Canceled)
			assert.ErrorContains(t, err, "the archive was not read to the end")
		})

		t.Run("a context that is cancelled already reads nothing", func(t *testing.T) {
			RunSetup(t)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			s := store.NewFakeStore(store.NewFiles(t.TempDir()))

			_, err := ExtractTarGz(ctx, bytes.NewReader(tarGz(t, member{name: "a", body: "1"})), s, t.TempDir())

			assert.ErrorIs(t, err, context.Canceled)
			assert.Empty(t, s.Keys(), "no blob was put")
		})

		t.Run("a directory to read in that cannot be made is an error", func(t *testing.T) {
			RunSetup(t)
			_, err := ExtractTarGz(context.Background(), bytes.NewReader(tarGz(t)), store.NewFiles(t.TempDir()), "/nonexistent/dir")

			require.Error(t, err)
			assert.ErrorContains(t, err, "cannot make a directory to read the archive in")
		})

		t.Run("a file that cannot be created is an error", func(t *testing.T) {
			RunSetup(t)
			openFileHook.WithValue(func(string, int, os.FileMode) (*os.File, error) {
				return nil, errors.New("no space")
			}).SetupInTest(t)

			_, err := ExtractTarGz(context.Background(), bytes.NewReader(tarGz(t, member{name: "a", body: "x"})), store.NewFiles(t.TempDir()), t.TempDir())

			require.Error(t, err)
			assert.ErrorContains(t, err, `entry "a"`)
			assert.ErrorContains(t, err, "no space")
		})

		t.Run("a store that cannot keep a file is an error", func(t *testing.T) {
			RunSetup(t)
			_, err := ExtractTarGz(context.Background(), bytes.NewReader(tarGz(t, member{name: "a", body: "x"})), failingStore{store.NewFiles(t.TempDir())}, t.TempDir())

			require.Error(t, err)
			assert.ErrorContains(t, err, `entry "a"`)
			assert.ErrorContains(t, err, "disk trouble")
		})
	})
}

// readDirNames are the names in the directory dir.
func readDirNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names, err
}
