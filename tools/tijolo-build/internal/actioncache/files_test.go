//go:build !notest

package actioncache

import (
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/instacart/go-testhooks/testhooks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
)

// action is an action key made from a word.
func action(word string) ActionKey { return sha256.Sum256([]byte(word)) }

// fileset is the key of a fileset made from a word.
func fileset(word string) key.Key {
	return key.Key{Domain: key.Det, Mode: key.Fileset, Sum: sha256.Sum256([]byte(word))}
}

func TestFiles(t *testing.T) {
	dir := func(t *testing.T) string { return filepath.Join(t.TempDir(), "cache") }
	leftovers := func(t *testing.T, root string) []os.DirEntry {
		t.Helper()
		entries, err := os.ReadDir(filepath.Join(root, "tmp"))
		if os.IsNotExist(err) {
			return nil
		}
		require.NoError(t, err)
		return entries
	}
	// writeRecord puts the text of a record where the cache keeps the record of a.
	writeRecord := func(t *testing.T, root string, a ActionKey, text string) {
		t.Helper()
		path := NewFiles(root).path(a)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(text), 0o644))
	}

	t.Run("a result is read back, for a deterministic and a non-deterministic fileset", func(t *testing.T) {
		for _, domain := range []key.Domain{key.Det, key.NonDet} {
			t.Run(string(domain), func(t *testing.T) {
				c := NewFiles(dir(t))
				want := Result{Outputs: fileset("outputs")}
				want.Outputs.Domain = domain

				require.NoError(t, c.Put(action("a"), want))
				got, err := c.Get(action("a"))

				require.NoError(t, err)
				assert.Equal(t, want, got)
			})
		}
	})

	t.Run("the record is one line of JSON that says its format", func(t *testing.T) {
		root := dir(t)
		c := NewFiles(root)
		r := Result{Outputs: fileset("outputs")}
		require.NoError(t, c.Put(action("a"), r))

		data, err := os.ReadFile(c.path(action("a")))

		require.NoError(t, err)
		assert.Equal(t, `{"format":"action/v1","outputs":"`+r.Outputs.String()+`"}`+"\n", string(data))
		assert.Equal(t, filepath.Join(root, "records", action("a").String()[:2], action("a").String()+".json"), c.path(action("a")))
		assert.Empty(t, leftovers(t, root))
	})

	t.Run("an action without a record is not found", func(t *testing.T) {
		c := NewFiles(dir(t))

		_, err := c.Get(action("never"))

		require.Error(t, err)
		assert.ErrorIs(t, err, ErrNotFound)
		assert.Contains(t, err.Error(), action("never").String())
	})

	t.Run("the last writer wins", func(t *testing.T) {
		c := NewFiles(dir(t))
		require.NoError(t, c.Put(action("a"), Result{Outputs: fileset("first")}))
		require.NoError(t, c.Put(action("a"), Result{Outputs: fileset("second")}))

		got, err := c.Get(action("a"))

		require.NoError(t, err)
		assert.Equal(t, fileset("second"), got.Outputs)
	})

	t.Run("other actions are not affected", func(t *testing.T) {
		c := NewFiles(dir(t))
		require.NoError(t, c.Put(action("a"), Result{Outputs: fileset("one")}))
		require.NoError(t, c.Put(action("b"), Result{Outputs: fileset("two")}))

		a, err := c.Get(action("a"))
		require.NoError(t, err)
		b, err := c.Get(action("b"))
		require.NoError(t, err)

		assert.Equal(t, fileset("one"), a.Outputs)
		assert.Equal(t, fileset("two"), b.Outputs)
	})

	t.Run("a result that is not the key of a fileset is rejected and nothing is written", func(t *testing.T) {
		for name, k := range map[string]key.Key{
			"a file":  {Domain: key.Det, Mode: key.File},
			"invalid": {},
		} {
			t.Run(name, func(t *testing.T) {
				root := dir(t)
				c := NewFiles(root)

				err := c.Put(action("a"), Result{Outputs: k})

				require.Error(t, err)
				assert.Contains(t, err.Error(), "must be the key of a fileset")
				_, getErr := c.Get(action("a"))
				assert.ErrorIs(t, getErr, ErrNotFound)
				assert.Empty(t, leftovers(t, root))
			})
		}
	})

	t.Run("a record in another format is a miss, and is replaced by the next Put", func(t *testing.T) {
		root := dir(t)
		writeRecord(t, root, action("a"), `{"format":"action/v2","outputs":"anything","more":1}`)
		c := NewFiles(root)

		_, err := c.Get(action("a"))
		require.ErrorIs(t, err, ErrNotFound)
		assert.Contains(t, err.Error(), `has the format "action/v2", not "action/v1"`)

		require.NoError(t, c.Put(action("a"), Result{Outputs: fileset("x")}))
		got, err := c.Get(action("a"))
		require.NoError(t, err)
		assert.Equal(t, fileset("x"), got.Outputs)
	})

	t.Run("a record without a format is a record in another format: a miss", func(t *testing.T) {
		root := dir(t)
		writeRecord(t, root, action("a"), `{"outputs":"`+fileset("x").String()+`"}`)

		_, err := NewFiles(root).Get(action("a"))

		require.ErrorIs(t, err, ErrNotFound)
		assert.Contains(t, err.Error(), `has the format "", not "action/v1"`)
	})

	t.Run("a record that is not what its format says is an error, not a miss", func(t *testing.T) {
		good := fileset("x").String()
		file := key.Key{Domain: key.Det, Mode: key.File, Sum: sha256.Sum256([]byte("x"))}.String()
		for name, tc := range map[string]struct{ text, want string }{
			"empty":                 {``, "the record is not a JSON object with a string format"},
			"not JSON":              {`hello`, "the record is not a JSON object with a string format"},
			"an unknown field":      {`{"format":"action/v1","outputs":"` + good + `","extra":1}`, "the record is not a valid action/v1"},
			"a wrong type":          {`{"format":"action/v1","outputs":5}`, "the record is not a valid action/v1"},
			"outputs missing":       {`{"format":"action/v1"}`, "the record has invalid outputs"},
			"outputs not a key":     {`{"format":"action/v1","outputs":"nope"}`, "the record has invalid outputs"},
			"outputs not a fileset": {`{"format":"action/v1","outputs":"` + file + `"}`, "must be the key of a fileset"},
		} {
			t.Run(name, func(t *testing.T) {
				root := dir(t)
				writeRecord(t, root, action("a"), tc.text)

				_, err := NewFiles(root).Get(action("a"))

				require.Error(t, err)
				assert.NotErrorIs(t, err, ErrNotFound)
				assert.Contains(t, err.Error(), tc.want)
			})
		}
	})

	t.Run("a cache that cannot be looked into is an error, not a miss", func(t *testing.T) {
		root := dir(t)
		require.NoError(t, os.MkdirAll(root, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "records"), []byte("x"), 0o644)) // a file where the directory goes

		_, err := NewFiles(root).Get(action("a"))

		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrNotFound)
	})

	t.Run("a cache that cannot be written is an error and leaves nothing", func(t *testing.T) {
		parent := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(parent, "file"), []byte("x"), 0o644))
		require.Error(t, NewFiles(filepath.Join(parent, "file", "cache")).Put(action("a"), Result{Outputs: fileset("x")})) // under a file

		root := dir(t)
		require.NoError(t, os.MkdirAll(root, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "records"), []byte("x"), 0o644)) // a file where the directory goes
		require.Error(t, NewFiles(root).Put(action("a"), Result{Outputs: fileset("x")}))
		assert.Empty(t, leftovers(t, root))
	})

	t.Run("a temporary file that cannot be made is an error", func(t *testing.T) {
		root := dir(t)
		tmp := filepath.Join(root, "tmp")
		require.NoError(t, os.MkdirAll(tmp, 0o755))
		require.NoError(t, os.Chmod(tmp, 0o555))
		t.Cleanup(func() { _ = os.Chmod(tmp, 0o755) })
		if f, err := os.Create(filepath.Join(tmp, "probe")); err == nil { // a user that can write anyway (root)
			f.Close()
			t.Skip("this user can write to a read-only directory")
		}

		require.Error(t, NewFiles(root).Put(action("a"), Result{Outputs: fileset("x")}))
	})

	for name, hook := range map[string]interface {
		WithError(error) testhooks.WithSetup
	}{"sync": syncErrHook, "rename": renameErrHook} {
		t.Run("a failing "+name+" is an error and leaves nothing in tmp", func(t *testing.T) {
			root := dir(t)
			c := NewFiles(root)
			require.NoError(t, c.Put(action("a"), Result{Outputs: fileset("old")}))
			hook.WithError(errors.New("disk trouble")).SetupInTest(t)

			err := c.Put(action("a"), Result{Outputs: fileset("new")})

			require.Error(t, err)
			assert.Contains(t, err.Error(), "disk trouble")
			assert.Empty(t, leftovers(t, root))
			if name == "sync" { // a failed sync keeps the old record (the hook replaces the error of a rename that did happen, so there the new one is in place)
				got, getErr := c.Get(action("a"))
				require.NoError(t, getErr)
				assert.Equal(t, fileset("old"), got.Outputs)
			}
		})
	}

	t.Run("several writers of the same action all succeed, and the record is one of theirs", func(t *testing.T) {
		root := dir(t)
		c := NewFiles(root)
		var wg sync.WaitGroup
		errs := make(chan error, 16)
		for i := range 16 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs <- c.Put(action("a"), Result{Outputs: fileset(strings.Repeat("x", i))})
			}()
		}
		wg.Wait()
		close(errs)

		for err := range errs {
			require.NoError(t, err)
		}
		got, err := c.Get(action("a"))
		require.NoError(t, err)
		assert.True(t, got.Outputs.Valid() && got.Outputs.Mode.IsFileset())
		assert.Empty(t, leftovers(t, root))
	})
}
