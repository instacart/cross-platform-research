package manifest

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/gowebpki/jcs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
)

// The random data of the tests comes from a generator with a fixed seed, so every
// run sees the same manifests (and a failure can be reproduced).
const (
	seedHigh = 0x7469_6a6f_6c6f
	seedLow  = 0x6d61_6e69_6665_7374
)

func newRand() *rand.Rand { return rand.New(rand.NewPCG(seedHigh, seedLow)) }

// fileKey is the key of some bytes, as a file.
func fileKey(content string) key.Key {
	return key.Key{Domain: key.Det, Mode: key.File, Sum: sha256.Sum256([]byte(content))}
}

// hello and world are two keys with a known text.
var (
	hello = fileKey("hello")
	world = key.Key{Domain: key.Det, Mode: key.Exec, Sum: sha256.Sum256([]byte("world"))}
)

// randomManifest builds a manifest of up to a dozen entries whose paths are made
// of ASCII, quotes, control characters, accented letters, characters outside the
// first plane and a few that sort differently in UTF-8 and in UTF-16.
func randomManifest(rng *rand.Rand) Manifest {
	alphabet := []rune("abcXYZ019 ._-\"'<>&\t\n\r\f\b\x01\x1f\x7f\u00e9\u20ac\u2028\u2029\uff5e\ue000\ufffd\u0301\u6f22\U0001F600\U00010000")
	component := func() string {
		var b strings.Builder
		for i, n := 0, 1+rng.IntN(6); i < n; i++ {
			b.WriteRune(alphabet[rng.IntN(len(alphabet))])
		}
		if c := b.String(); c == "." || c == ".." {
			return c + "x"
		}
		return b.String()
	}
	modes := []key.Mode{key.File, key.Exec, key.Fileset}
	domains := []key.Domain{key.Det, key.NonDet}
	m := Manifest{Entries: map[string]key.Key{}}
	for i, n := 0, rng.IntN(13); i < n; i++ {
		parts := make([]string, 1+rng.IntN(3))
		for j := range parts {
			parts[j] = component()
		}
		var sum [32]byte
		for j := range sum {
			sum[j] = byte(rng.Uint32())
		}
		path := strings.Join(parts, "/")
		if overlaps(m.Entries, path) {
			continue
		}
		m.Entries[path] = key.Key{Domain: domains[rng.IntN(2)], Mode: modes[rng.IntN(3)], Sum: sum}
	}
	return m
}

// overlaps reports whether path is inside one of the entries or one of them is
// inside it.
func overlaps(entries map[string]key.Key, path string) bool {
	for other := range entries {
		if strings.HasPrefix(other, path+"/") || strings.HasPrefix(path, other+"/") {
			return true
		}
	}
	return false
}

func TestManifest(t *testing.T) {
	t.Run("Encode writes the canonical bytes", func(t *testing.T) {
		entry := func(path string, k key.Key) string { return `{"key":"` + k.String() + `","path":"` + path + `"}` }
		for _, tc := range []struct {
			name    string
			entries map[string]key.Key
			want    string
		}{
			{"an empty fileset", map[string]key.Key{}, `{"entries":[],"format":"fileset/v1"}`},
			{"a nil map is empty", nil, `{"entries":[],"format":"fileset/v1"}`},
			{"one file", map[string]key.Key{"a.txt": hello},
				`{"entries":[` + entry("a.txt", hello) + `],"format":"fileset/v1"}`},
			{"entries are sorted by path, and a slash is not escaped", map[string]key.Key{"b/c": world, "a": hello, "b0": hello},
				`{"entries":[` + entry("a", hello) + `,` + entry("b/c", world) + `,` + entry("b0", hello) + `],"format":"fileset/v1"}`},
			{"a quote and non-ASCII are written as they are, a control character is escaped", map[string]key.Key{"q\"é\n\u007f": hello},
				`{"entries":[` + entry("q\\\"é\\n\u007f", hello) + `],"format":"fileset/v1"}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got, err := Manifest{Entries: tc.entries}.Encode()

				require.NoError(t, err)
				assert.Equal(t, tc.want, string(got))
			})
		}
	})

	t.Run("the entries are sorted by the bytes of their UTF-8 paths, in an array", func(t *testing.T) {
		// RFC 8785 orders the keys of an object by UTF-16 code unit, which differs from
		// the UTF-8 order for some characters (U+FF5E sorts before U+1F600 by UTF-8
		// bytes and after it by UTF-16). The paths are not object keys here, but array
		// entries in an order of our own, so that rule never applies.
		const fullwidthTilde, grinning = "\uff5e", "\U0001F600"
		require.Less(t, strings.Compare(fullwidthTilde, grinning), 0)

		got, err := Manifest{Entries: map[string]key.Key{grinning: world, fullwidthTilde: hello, "z": hello, "\u00e9": hello}}.Encode()

		require.NoError(t, err)
		order := []string{"z", "\u00e9", fullwidthTilde, grinning} // the UTF-8 byte order
		last := -1
		for _, path := range order {
			i := bytes.Index(got, []byte(`"path":"`+path+`"`))
			require.Greater(t, i, last, "%q comes after the previous one", path)
			last = i
		}
	})

	t.Run("appendString writes the escapes the RFC requires and no others", func(t *testing.T) {
		for in, want := range map[string]string{
			"plain":              `"plain"`,
			"a/b":                `"a/b"`,
			`"`:                  `"\""`,
			`\`:                  `"\\"`,
			"\b\t\n\f\r":         `"\b\t\n\f\r"`,
			"\x00":               `"\u0000"`,
			"\x01\x1f":           `"\u0001\u001f"`,
			"\x0b\x0e":           `"\u000b\u000e"`,
			"\x7f":               "\"\x7f\"",
			"é€\u2028\U0001F600": "\"é€\u2028\U0001F600\"",
			"<>&":                `"<>&"`,
		} {
			var b bytes.Buffer
			appendString(&b, in)
			assert.Equal(t, want, b.String(), "%q", in)
		}
	})

	t.Run("Encode rejects a path that is not valid", func(t *testing.T) {
		for _, tc := range []struct{ path, want string }{
			{"", "the path is empty"},
			{".", "must be relative and clean"},
			{"..", "must be relative and clean"},
			{"a/../b", "must be relative and clean"},
			{"./a", "must be relative and clean"},
			{"/abs", "must be relative and clean"},
			{"a/", "must be relative and clean"},
			{"a//b", "must be relative and clean"},
			{`a\b`, "has a backslash"},
			{"a\xffb", "not valid UTF-8"},
		} {
			t.Run(fmt.Sprintf("%q", tc.path), func(t *testing.T) {
				_, err := Manifest{Entries: map[string]key.Key{tc.path: hello}}.Encode()

				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.want)
				assert.Contains(t, err.Error(), "entry")
			})
		}
	})

	t.Run("Encode rejects a path that is inside another path of the manifest", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			entries map[string]key.Key
			want    string
		}{
			{"a file and a path under it", map[string]key.Key{"b": hello, "b/c": world}, `entry "b/c" is inside "b"`},
			{"a deeper path", map[string]key.Key{"a/b": hello, "a/b/c/d": world}, `entry "a/b/c/d" is inside "a/b"`},
			{"a parent that is a fileset entry", map[string]key.Key{"x": {Domain: key.Det, Mode: key.Fileset, Sum: hello.Sum}, "x/y": hello}, `entry "x/y" is inside "x"`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := Manifest{Entries: tc.entries}.Encode()

				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.want)
			})
		}

		_, err := Manifest{Entries: map[string]key.Key{"b": hello, "bb": hello, "b-c/d": hello, "c/d": hello}}.Encode()
		assert.NoError(t, err, "a name that only starts like another one is not inside it")
	})

	t.Run("Encode rejects a key that is not valid", func(t *testing.T) {
		_, err := Manifest{Entries: map[string]key.Key{"a": {}}}.Encode()

		require.Error(t, err)
		assert.Contains(t, err.Error(), `entry "a" has a key that is not valid`)
	})

	t.Run("Key is the sha256 of the canonical bytes, as a fileset", func(t *testing.T) {
		m := Manifest{Entries: map[string]key.Key{"a": hello, "b": world}}
		b, err := m.Encode()
		require.NoError(t, err)

		k, err := m.Key()

		require.NoError(t, err)
		assert.Equal(t, key.Key{Domain: key.Det, Mode: key.Fileset, Sum: sha256.Sum256(b)}, k)
		assert.True(t, strings.HasPrefix(k.String(), "d:040000:"))
	})

	t.Run("the key does not depend on the order the entries were added in", func(t *testing.T) {
		first := Manifest{Entries: map[string]key.Key{}}
		second := Manifest{Entries: map[string]key.Key{}}
		paths := []string{"z", "y/x", "a", "m/n/o", "é"}
		for i, p := range paths {
			first.Entries[p] = fileKey(p)
			second.Entries[paths[len(paths)-1-i]] = fileKey(paths[len(paths)-1-i])
		}

		k1, err := first.Key()
		require.NoError(t, err)
		k2, err := second.Key()
		require.NoError(t, err)
		assert.Equal(t, k1, k2)
	})

	t.Run("a changed byte or a changed mode gives another key", func(t *testing.T) {
		base := Manifest{Entries: map[string]key.Key{"a": fileKey("one")}}
		changed := Manifest{Entries: map[string]key.Key{"a": fileKey("two")}}
		exec := Manifest{Entries: map[string]key.Key{"a": {Domain: key.Det, Mode: key.Exec, Sum: fileKey("one").Sum}}}
		renamed := Manifest{Entries: map[string]key.Key{"b": fileKey("one")}}

		kb, err := base.Key()
		require.NoError(t, err)
		for name, other := range map[string]Manifest{"content": changed, "executable bit": exec, "path": renamed} {
			ko, err := other.Key()
			require.NoError(t, err)
			assert.NotEqual(t, kb, ko, name)
		}
	})

	t.Run("a fileset with an entry that cannot be recomputed is not deterministic", func(t *testing.T) {
		nd := key.Key{Domain: key.NonDet, Mode: key.File, Sum: hello.Sum}

		k, err := Manifest{Entries: map[string]key.Key{"a": hello, "log": nd}}.Key()

		require.NoError(t, err)
		assert.Equal(t, key.NonDet, k.Domain)
		assert.Equal(t, key.Fileset, k.Mode)
	})

	t.Run("Key fails when the manifest cannot be encoded", func(t *testing.T) {
		_, err := Manifest{Entries: map[string]key.Key{"/abs": hello}}.Key()

		require.Error(t, err)
	})

	t.Run("Decode reads what Encode wrote", func(t *testing.T) {
		for _, m := range []Manifest{
			{Entries: map[string]key.Key{}},
			{Entries: map[string]key.Key{"a": hello}},
			{Entries: map[string]key.Key{"b/c": world, "a": hello, "q\"é\n": hello, "\U0001F600": world}},
			{Entries: map[string]key.Key{"nested": {Domain: key.Det, Mode: key.Fileset, Sum: hello.Sum}}},
		} {
			b, err := m.Encode()
			require.NoError(t, err)

			got, err := Decode(b)

			require.NoError(t, err, string(b))
			assert.Equal(t, m, got)
		}
	})

	t.Run("Decode rejects what is not the canonical encoding of a manifest", func(t *testing.T) {
		k := hello.String()
		entry := func(path string) string { return `{"key":"` + k + `","path":"` + path + `"}` }
		doc := func(entries ...string) string {
			return `{"entries":[` + strings.Join(entries, ",") + `],"format":"fileset/v1"}`
		}
		canonical := doc(entry("a"))
		_, err := Decode([]byte(canonical))
		require.NoError(t, err, "the base case is accepted")

		for _, tc := range []struct{ name, in, want string }{
			{"whitespace before", " " + canonical, "not in canonical form"},
			{"a newline after", canonical + "\n", "not in canonical form"},
			{"whitespace inside", `{"entries": [` + entry("a") + `],"format":"fileset/v1"}`, "not in canonical form"},
			{"the top-level keys in the other order", `{"format":"fileset/v1","entries":[` + entry("a") + `]}`, "not in canonical form"},
			{"the fields of an entry in the other order", `{"entries":[{"path":"a","key":"` + k + `"}],"format":"fileset/v1"}`, "not in canonical form"},
			{"the entries in the wrong order", doc(entry("b"), entry("a")), "not in canonical form"},
			{"the entries in UTF-16 order instead of UTF-8", doc(entry("\U0001F600"), entry("\uff5e")), "not in canonical form"},
			{"a path listed twice", doc(entry("a"), entry("a")), `entry "a" is listed twice`},
			{"an unknown field in the document", `{"entries":[` + entry("a") + `],"extra":"x","format":"fileset/v1"}`, "not in canonical form"},
			{"an unknown field in an entry", `{"entries":[{"extra":1,"key":"` + k + `","path":"a"}],"format":"fileset/v1"}`, "not in canonical form"},
			{"an entry without a path", `{"entries":[{"key":"` + k + `"}],"format":"fileset/v1"}`, "the path is empty"},
			{"an entry without a key", `{"entries":[{"path":"a"}],"format":"fileset/v1"}`, `entry "a"`},
			{"another version", `{"entries":[` + entry("a") + `],"format":"fileset/v2"}`, `is not a fileset/v1 document (its format field is "fileset/v2")`},
			{"no format field", `{"entries":[` + entry("a") + `]}`, `is not a fileset/v1 document (its format field is "")`},
			{"no entries", `{"format":"fileset/v1"}`, "not in canonical form"},
			{"null entries", `{"entries":null,"format":"fileset/v1"}`, "not in canonical form"},
			{"an escape of a plain letter", doc(entry(`\u0061`)), "not in canonical form"},
			{"an escaped slash", doc(entry(`a\/b`)), "not in canonical form"},
			{"a newline escaped as unicode", doc(entry(`a\u000ab`)), "not in canonical form"},
			{"an escape in uppercase hex", doc(entry(`a\u000Ab`)), "not in canonical form"},
			{"a raw control character", doc(entry("a\nb")), "not a JSON object"},
			{"bytes that are not UTF-8", doc(entry("a\xffb")), "not in canonical form"},
			{"something after the document", canonical + "x", "not a JSON object"},
			{"something else than an object", `[]`, "not a JSON object"},
			{"entries as an object, as a path to a key", `{"entries":{"a":"` + k + `"},"format":"fileset/v1"}`, "not a JSON object"},
			{"an entry that is not an object", `{"entries":["a"],"format":"fileset/v1"}`, "not a JSON object"},
			{"a key that is not a string", `{"entries":[{"key":1,"path":"a"}],"format":"fileset/v1"}`, "not a JSON object"},
			{"an empty input", ``, "not a JSON object"},
			{"a key that is not canonical", `{"entries":[{"key":"` + strings.ToUpper(k) + `","path":"a"}],"format":"fileset/v1"}`, `entry "a"`},
			{"a key that is not a key", `{"entries":[{"key":"nope","path":"a"}],"format":"fileset/v1"}`, `entry "a"`},
			{"a path that is not clean", doc(entry("a/../b")), `entry "a/../b"`},
			{"an empty path", doc(entry("")), "the path is empty"},
			{"a path inside another", doc(entry("a"), entry("a/b")), `entry "a/b" is inside "a"`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := Decode([]byte(tc.in))

				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.want)
			})
		}
	})

	t.Run("the first byte that differs is named", func(t *testing.T) {
		_, err := Decode([]byte(`{"entries": [],"format":"fileset/v1"}`))

		require.Error(t, err)
		assert.Contains(t, err.Error(), "at byte 11", "the space after {\"entries\": is at index 11")
		assert.Equal(t, 3, firstDifference([]byte("abcd"), []byte("abcXe")))
		assert.Equal(t, 2, firstDifference([]byte("ab"), []byte("abc")))
	})

	t.Run("against a random sample with a fixed seed", func(t *testing.T) {
		t.Run("the encoding is the one a JCS library gives, for 2000 random manifests with a fixed seed", func(t *testing.T) {
			rng := newRand()
			nonEmpty := 0
			for i := 0; i < 2000; i++ {
				m := randomManifest(rng)
				// The same array, in the same order (the library does not reorder an array),
				// written by encoding/json, which is not canonical (it escapes <, > and &, and
				// the line separators, and orders the fields of an object by byte): the
				// library canonicalizes its output.
				paths := make([]string, 0, len(m.Entries))
				for path := range m.Entries {
					paths = append(paths, path)
				}
				slices.Sort(paths)
				entries := make([]map[string]string, 0, len(paths))
				for _, path := range paths {
					entries = append(entries, map[string]string{"path": path, "key": m.Entries[path].String()})
				}
				plain, err := json.Marshal(map[string]any{"format": marker, "entries": entries})
				require.NoError(t, err)
				want, err := jcs.Transform(plain)
				require.NoError(t, err)

				got, err := m.Encode()

				require.NoError(t, err)
				require.Equal(t, string(want), string(got), "manifest %d of the seeded sequence", i)
				if len(m.Entries) > 0 {
					nonEmpty++
				}
			}
			assert.Greater(t, nonEmpty, 1500, "most of the manifests have entries")
		})

		t.Run("Decode reads back every random manifest", func(t *testing.T) {
			rng := newRand()
			for i := 0; i < 2000; i++ {
				m := randomManifest(rng)
				b, err := m.Encode()
				require.NoError(t, err)

				got, err := Decode(b)

				require.NoError(t, err, "manifest %d: %s", i, b)
				require.Equal(t, m, got, "manifest %d", i)
			}
		})

		t.Run("whatever Decode accepts after one change is its own canonical encoding", func(t *testing.T) {
			rng := newRand()
			changes := []byte(" \"\\,:{}\x00\xffAe\n/")
			accepted, tried := 0, 0
			for i := 0; i < 150; i++ {
				b, err := randomManifest(rng).Encode()
				require.NoError(t, err)
				for j := 0; j < 12; j++ {
					mutated := slices.Clone(b)
					pos := rng.IntN(len(mutated))
					switch rng.IntN(3) {
					case 0: // change a byte
						mutated[pos] = changes[rng.IntN(len(changes))]
					case 1: // insert a byte
						mutated = append(mutated[:pos], append([]byte{changes[rng.IntN(len(changes))]}, mutated[pos:]...)...)
					default: // delete a byte
						mutated = append(mutated[:pos], mutated[pos+1:]...)
					}
					tried++
					m, err := Decode(mutated)
					if err != nil {
						continue
					}
					accepted++
					again, err := m.Encode()
					require.NoError(t, err)
					require.Equal(t, string(mutated), string(again), "accepted but not canonical")
				}
			}
			assert.Greater(t, tried, 1000)
			assert.Greater(t, accepted, 0, "some changes leave a valid manifest (a change inside a path, for example)")
		})
	})
}
