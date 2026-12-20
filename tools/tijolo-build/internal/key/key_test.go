//go:build !notest

package key

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sum is the sha256 of "hello", written out.
const sum = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"

func TestKey(t *testing.T) {
	t.Run("Parse accepts the six keys, and prints them as they were written", func(t *testing.T) {
		for _, tc := range []struct {
			in            string
			domain        Domain
			mode          Mode
			deterministic bool
			fileset       bool
			executable    bool
		}{
			{"d:100644:" + sum, Det, File, true, false, false},
			{"d:100755:" + sum, Det, Exec, true, false, true},
			{"d:040000:" + sum, Det, Fileset, true, true, false},
			{"n:100644:" + sum, NonDet, File, false, false, false},
			{"n:100755:" + sum, NonDet, Exec, false, false, true},
			{"n:040000:" + sum, NonDet, Fileset, false, true, false},
		} {
			t.Run(tc.in, func(t *testing.T) {
				k, err := Parse(tc.in)

				require.NoError(t, err)
				assert.Equal(t, tc.domain, k.Domain)
				assert.Equal(t, tc.mode, k.Mode)
				assert.True(t, k.Valid())
				assert.Equal(t, tc.deterministic, k.Deterministic())
				assert.Equal(t, tc.fileset, k.Mode.IsFileset())
				assert.Equal(t, tc.executable, k.Mode.IsExecutable())
				assert.Equal(t, sha256.Sum256([]byte("hello")), k.Sum)
				assert.Equal(t, tc.in, k.String())
			})
		}
	})

	t.Run("the modes are the numbers git has", func(t *testing.T) {
		assert.Equal(t, Mode(33188), File, "100644 octal")
		assert.Equal(t, Mode(33261), Exec, "100755 octal")
		assert.Equal(t, Mode(16384), Fileset, "040000 octal")
		assert.Equal(t, []string{"100644", "100755", "040000"}, []string{File.String(), Exec.String(), Fileset.String()})
		assert.Equal(t, []Mode{File, Exec, Fileset}, supported, "the supported modes are file, executable and fileset")
		assert.Equal(t, "000000", Mode(0).String())
	})

	t.Run("Parse rejects what is not canonical, and says what is supported", func(t *testing.T) {
		unsupported := "the supported modes are 100644 (a file), 100755 (an executable) and 040000 (a fileset)"
		for _, tc := range []struct{ in, want string }{
			{"", "a key is <domain>:<mode>:<sha256>"},
			{"d:100644", "a key is <domain>:<mode>:<sha256>"},
			{"d:100644:" + sum + ":x", "a key is <domain>:<mode>:<sha256>"},
			{"x:100644:" + sum, `the domain "x" must be d`},
			{"D:100644:" + sum, `the domain "D" must be d`},
			{"nd:100644:" + sum, `the domain "nd" must be d`},
			{" d:100644:" + sum, `the domain " d" must be d`},
			{"d::" + sum, `the mode "" is not supported: ` + unsupported},
			{"d:100664:" + sum, `the mode "100664" is not supported: ` + unsupported},
			{"d:0100644:" + sum, `the mode "0100644" is not supported: ` + unsupported},
			{"d:f:" + sum, `the mode "f" is not supported: ` + unsupported},
			{"d:40000:" + sum, `the mode "40000" is not supported: ` + unsupported},
			{"d:120000:" + sum, `the mode "120000" is not supported: ` + unsupported},
			{"n:160000:" + sum, `the mode "160000" is not supported: ` + unsupported},
			{"d:100644:", "the sha256 has 0 characters"},
			{"d:100644:" + sum[:63], "the sha256 has 63 characters"},
			{"d:100644:" + sum + "0", "the sha256 has 65 characters"},
			{"d:100644:" + strings.Repeat("g", 64), "the sha256 must be 64 hex digits"},
			{"d:100644: " + sum[1:], "the sha256 must be 64 hex digits"},
			{"d:100644:" + strings.ToUpper(sum), "must be written in lowercase: " + sum},
		} {
			t.Run(tc.in, func(t *testing.T) {
				_, err := Parse(tc.in)

				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.want)
				assert.Contains(t, err.Error(), `in key "`+tc.in+`"`, "the error names the key once")
				assert.Equal(t, 1, strings.Count(err.Error(), "in key "))
			})
		}
	})

	t.Run("the binary form is the domain letter, the mode as a 16-bit number, then the sum", func(t *testing.T) {
		k, err := Parse("d:100644:" + sum)
		require.NoError(t, err)

		b := k.Bytes()

		assert.Equal(t, byte('d'), b[0])
		assert.Equal(t, []byte{0x81, 0xA4}, b[1:3], "100644 octal is 0x81A4: the mode git has, big-endian")
		assert.Equal(t, k.Sum[:], b[3:])
		assert.Equal(t, "6481a4"+sum, hex.EncodeToString(b[:]), "0x64 is d, 0x81a4 the mode, then the sum")

		n, err := Parse("n:040000:" + sum)
		require.NoError(t, err)
		nb := n.Bytes()
		assert.Equal(t, []byte{'n', 0x40, 0x00}, nb[:3], "040000 octal is 0x4000")
	})

	t.Run("a key survives its text and its binary form", func(t *testing.T) {
		for _, domain := range []Domain{Det, NonDet} {
			for _, mode := range supported {
				k := Key{Domain: domain, Mode: mode, Sum: sha256.Sum256([]byte{byte(domain), byte(mode)})}

				parsed, err := Parse(k.String())
				require.NoError(t, err)
				assert.Equal(t, k, parsed)

				back, err := FromBytes(k.Bytes())
				require.NoError(t, err)
				assert.Equal(t, k, back)
			}
		}
	})

	t.Run("FromBytes rejects a domain or a mode that is not supported", func(t *testing.T) {
		valid, err := Parse("d:100644:" + sum)
		require.NoError(t, err)
		for name, change := range map[string]func(b *[Size]byte){
			"a zero domain":      func(b *[Size]byte) { b[0] = 0 },
			"another letter":     func(b *[Size]byte) { b[0] = 'x' },
			"an uppercase D":     func(b *[Size]byte) { b[0] = 'D' },
			"a symlink mode":     func(b *[Size]byte) { b[1], b[2] = 0xA0, 0x00 }, // 120000 octal
			"a submodule mode":   func(b *[Size]byte) { b[1], b[2] = 0xE0, 0x00 }, // 160000 octal
			"a zero mode":        func(b *[Size]byte) { b[1], b[2] = 0, 0 },
			"a mode one bit off": func(b *[Size]byte) { b[2] ^= 1 },
		} {
			t.Run(name, func(t *testing.T) {
				b := valid.Bytes()
				change(&b)

				_, err := FromBytes(b)

				require.Error(t, err)
				assert.Contains(t, err.Error(), "which is not a key")
			})
		}
	})

	t.Run("the zero Key is invalid", func(t *testing.T) {
		var k Key

		assert.False(t, k.Valid())
		assert.Equal(t, "invalid", k.String())
		assert.False(t, Domain(0).Valid())
		assert.False(t, Mode(0).Valid())
	})

	t.Run("the error of a bad hex digit keeps the cause", func(t *testing.T) {
		_, err := Parse("d:100644:" + strings.Repeat("g", 64))

		var bad hex.InvalidByteError
		assert.True(t, errors.As(err, &bad), "the hex error is still in the chain")
	})

	t.Run("a key has one spelling: whatever Parse accepts after one edit prints as written", func(t *testing.T) {
		// Take each valid key and make every single-character change, insertion and
		// deletion from a small alphabet; whatever is still accepted must print back
		// exactly as it was written.
		alphabet := "dnDN:0145678afAFg \x00"
		accepted, tried := 0, 0
		for _, domain := range []Domain{Det, NonDet} {
			for _, mode := range supported {
				s := Key{Domain: domain, Mode: mode, Sum: sha256.Sum256([]byte("hello"))}.String()
				var edits []string
				for i := 0; i <= len(s); i++ {
					for _, c := range alphabet {
						edits = append(edits, s[:i]+string(c)+s[i:]) // insertion
						if i < len(s) {
							edits = append(edits, s[:i]+string(c)+s[i+1:]) // change
						}
					}
					if i < len(s) {
						edits = append(edits, s[:i]+s[i+1:]) // deletion
					}
				}
				for _, e := range edits {
					tried++
					if k, err := Parse(e); err == nil {
						accepted++
						assert.Equal(t, e, k.String(), "%q is accepted but prints differently", e)
					}
				}
			}
		}

		assert.Greater(t, tried, 1000)
		assert.Greater(t, accepted, 0, "some of the edits are themselves valid keys (a change that keeps the key valid)")
	})

	t.Run("assigning a Key copies it: changing the copy does not change the original", func(t *testing.T) {
		// The fakes keep keys, and rely on the sum being an array, not a slice.
		orig := Key{Domain: Det, Mode: File, Sum: [32]byte{1, 2, 3}}
		want := Key{Domain: Det, Mode: File, Sum: [32]byte{1, 2, 3}}

		copied := orig
		copied.Domain = NonDet
		copied.Mode = Exec
		copied.Sum[0] = 9

		assert.Equal(t, want, orig)
	})
}
