// Package key parses and prints the keys of content: what a build refers to when
// it names bytes (a file) or a set of files (a fileset).
//
// A key is a domain, a mode and a sha256, written as three colon-separated
// fields:
//
//	d:100644:<64 lowercase hex digits>
//
// The domain is d (deterministic: it can be recomputed) or n (not recomputable:
// the bytes live in a pack and must be kept). The mode is inspired by the git
// modes, written as git ls-tree prints them (six octal digits): 100644 is a file,
// 100755 an executable file and 040000 a fileset (a manifest). It is not a
// mapping onto git trees (a manifest is flat, with full paths, and its hash is a
// sha256 of its own bytes). The modes that git has for a symlink (120000) and a
// submodule (160000) are reserved: for now they are rejected like any other mode.
// The sha256 is the hash of the bytes the key refers to; the mode lives in the key
// and not in the bytes, so a file is its raw bytes.
//
// A key has a single spelling: Parse rejects anything else. It also has a fixed
// binary form of 35 bytes (the domain, the mode as a big-endian 16-bit number, as
// git has it, and the 32 bytes of the sum), which suits a fixed-size index.
package key

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"github.com/instacart/go-merrors/merrors"
)

// Domain says whether the content of a key can be recomputed.
type Domain byte

const (
	// Det is deterministic content: it can be recomputed, so it is trusted and
	// rebuilt lazily. It is written d.
	Det Domain = 'd'
	// NonDet is content that cannot be recomputed to the same bytes: it lives in a
	// pack and must be kept. It is written n.
	NonDet Domain = 'n'
)

// Valid reports whether d is Det or NonDet.
func (d Domain) Valid() bool { return d == Det || d == NonDet }

// Mode is a git-style mode, the number git keeps in a tree entry: it says what a
// key refers to.
type Mode uint16

const (
	// File is a file: 100644.
	File Mode = 0o100644
	// Exec is an executable file: 100755.
	Exec Mode = 0o100755
	// Fileset is a fileset, a manifest: 040000.
	Fileset Mode = 0o040000
)

// supported lists the modes that a key may have.
var supported = []Mode{File, Exec, Fileset}

// Valid reports whether m is one of the supported modes.
func (m Mode) Valid() bool { return slices.Contains(supported, m) }

// String writes the mode as git ls-tree does: six octal digits.
func (m Mode) String() string { return fmt.Sprintf("%06o", uint16(m)) }

// IsFileset reports whether m is a fileset (a manifest).
func (m Mode) IsFileset() bool { return m == Fileset }

// IsExecutable reports whether m is an executable file.
func (m Mode) IsExecutable() bool { return m == Exec }

// Size is the length of the binary form of a key.
const Size = 35

// Key is a domain, a mode and a sha256. The zero Key is invalid.
type Key struct {
	Domain Domain
	Mode   Mode
	// Sum is the sha256 of the bytes the key refers to.
	Sum [32]byte
}

// Valid reports whether the domain and the mode of the key are valid.
func (k Key) Valid() bool { return k.Domain.Valid() && k.Mode.Valid() }

// Deterministic reports whether the domain of the key is Det.
func (k Key) Deterministic() bool { return k.Domain == Det }

// String prints the key in its canonical form. An invalid key prints as
// "invalid".
func (k Key) String() string {
	if !k.Valid() {
		return "invalid"
	}
	return string(rune(k.Domain)) + ":" + k.Mode.String() + ":" + hex.EncodeToString(k.Sum[:])
}

// Bytes is the binary form: the domain (the letter d or n), the mode as a
// big-endian 16-bit number, then the sum.
func (k Key) Bytes() [Size]byte {
	var b [Size]byte
	b[0] = byte(k.Domain)
	binary.BigEndian.PutUint16(b[1:3], uint16(k.Mode))
	copy(b[3:], k.Sum[:])
	return b
}

// FromBytes reads the binary form.
func FromBytes(b [Size]byte) (Key, error) {
	k := Key{Domain: Domain(b[0]), Mode: Mode(binary.BigEndian.Uint16(b[1:3]))}
	copy(k.Sum[:], b[3:])
	if !k.Valid() {
		return Key{}, merrors.Errorf("the binary form has the domain %#x and the mode %06o, which is not a key (the domain is d or n and the mode is 100644, 100755 or 040000)", b[0], uint16(k.Mode))
	}
	return k, nil
}

// Parse reads a key. It rejects anything that is not in canonical form.
func Parse(s string) (Key, error) {
	k, err := parse(s)
	if err != nil {
		return Key{}, merrors.Wrap(err, merrors.WithMessagef("in key %q", s))
	}
	return k, nil
}

// parse is Parse without naming the key in the error.
func parse(s string) (Key, error) {
	fields := strings.Split(s, ":")
	if len(fields) != 3 {
		return Key{}, merrors.Errorf("a key is <domain>:<mode>:<sha256>, as in d:100644:<64 hex digits>")
	}
	domain, mode, sum := fields[0], fields[1], fields[2]
	k := Key{}
	switch domain {
	case "d":
		k.Domain = Det
	case "n":
		k.Domain = NonDet
	default:
		return Key{}, merrors.Errorf("the domain %q must be d (deterministic) or n (not recomputable)", domain)
	}
	for _, m := range supported {
		if m.String() == mode {
			k.Mode = m
		}
	}
	if k.Mode == 0 {
		return Key{}, merrors.Errorf("the mode %q is not supported: the supported modes are 100644 (a file), 100755 (an executable) and 040000 (a fileset)", mode)
	}
	if len(sum) != 64 {
		return Key{}, merrors.Errorf("the sha256 has %d characters and must have 64 hex digits", len(sum))
	}
	raw, err := hex.DecodeString(sum)
	if err != nil {
		return Key{}, merrors.Wrap(err, merrors.WithMessagef("the sha256 must be 64 hex digits"))
	}
	if sum != strings.ToLower(sum) {
		return Key{}, merrors.Errorf("the sha256 must be written in lowercase: %s", strings.ToLower(sum))
	}
	copy(k.Sum[:], raw)
	return k, nil
}
