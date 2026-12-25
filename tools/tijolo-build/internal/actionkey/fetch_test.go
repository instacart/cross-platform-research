package actionkey

import (
	"crypto/sha256"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFetch(t *testing.T) {
	base := Fetch{SHA256: sha256.Sum256([]byte("a toolchain")), Format: "tar.gz"}
	keyOf := func(t *testing.T, f Fetch) string {
		k, err := f.Key()
		require.NoError(t, err)
		return k.String()
	}

	t.Run("Key", func(t *testing.T) {
		t.Run("the same fetch has the same key", func(t *testing.T) {
			assert.Equal(t, keyOf(t, base), keyOf(t, base))
		})

		t.Run("the key does not change by accident", func(t *testing.T) {
			// A change here means every recorded fetch is lost: it is a decision to
			// make, together with a new marker.
			assert.Equal(t, "7f005e5b15485ec11ba590d4b346585f8a1489fb71c486a960754fd7a269e55b", keyOf(t, base))
		})

		t.Run("each field changes the key", func(t *testing.T) {
			file := Fetch{SHA256: base.SHA256, Path: "tool"}
			for name, c := range map[string]struct{ against, f Fetch }{
				"digest":     {base, Fetch{SHA256: sha256.Sum256([]byte("another")), Format: base.Format}},
				"format":     {base, Fetch{SHA256: base.SHA256, Path: "tool"}},
				"path":       {file, Fetch{SHA256: base.SHA256, Path: "other"}},
				"executable": {file, Fetch{SHA256: base.SHA256, Path: "tool", Executable: true}},
			} {
				t.Run(name, func(t *testing.T) {
					assert.NotEqual(t, keyOf(t, c.against), keyOf(t, c.f))
				})
			}
		})

		t.Run("fields that run together are told apart", func(t *testing.T) {
			a := Fetch{SHA256: base.SHA256, Format: "ab"}
			b := Fetch{SHA256: base.SHA256, Format: "a"}
			c := Fetch{SHA256: base.SHA256, Path: "ab"}
			d := Fetch{SHA256: base.SHA256, Path: "a"}

			assert.NotEqual(t, keyOf(t, a), keyOf(t, b))
			assert.NotEqual(t, keyOf(t, c), keyOf(t, d))
		})

		t.Run("it is not the key of an action", func(t *testing.T) {
			assert.NotEqual(t, Action{Kind: "fetch"}.Key().String(), keyOf(t, Fetch{Path: "tool"}))
		})

		t.Run("a download that is kept as one file needs the path", func(t *testing.T) {
			_, err := Fetch{SHA256: base.SHA256}.Key()

			require.Error(t, err)
			assert.ErrorContains(t, err, "needs the path to keep the file under")
		})

		t.Run("a path or an executable bit with a format is an error", func(t *testing.T) {
			for name, f := range map[string]Fetch{
				"path":       {SHA256: base.SHA256, Format: "tar.gz", Path: "tool"},
				"executable": {SHA256: base.SHA256, Format: "tar.gz", Executable: true},
			} {
				t.Run(name, func(t *testing.T) {
					_, err := f.Key()

					require.Error(t, err)
					assert.ErrorContains(t, err, `the format "tar.gz" has no path and no executable bit of its own`)
				})
			}
		})
	})
}
