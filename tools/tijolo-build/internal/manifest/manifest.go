// Package manifest is the manifest of a fileset: the list of the files in it,
// each with the key of its content, in a canonical form.
//
// The form is canonical JSON (RFC 8785, the JSON Canonicalization Scheme) of
//
//	{"entries":[{"key":"<key>","path":"<path>"},...],"format":"fileset/v1"}
//
// with the keys of each object sorted (so "entries" comes before "format", and
// "key" before "path"), no whitespace, UTF-8, and only the escapes the RFC
// requires. The entries are an array, which the RFC leaves in the order it is
// written, and we write it sorted by path, in the order of the UTF-8 bytes of the
// paths. Using an array keeps the paths out of the keys of an object, whose order
// the RFC defines by UTF-16 code unit (not the same as the UTF-8 order for some
// characters), so nothing here depends on that rule.
//
// A manifest has exactly one such spelling: the key of a fileset is the sha256 of
// these bytes, so two spellings would be two filesets. Decode therefore rejects
// any bytes that are not the canonical encoding of what they say.
//
// The encoder is small and specific to this one shape, not a general
// canonicalizer: there are no numbers to write.
package manifest

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"io/fs"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/instacart/go-merrors/merrors"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
)

// marker is the value of the format field: the type and the version of the
// document.
const marker = "fileset/v1"

// Manifest maps the path of each file to the key of its content.
type Manifest struct {
	// Entries are the files, by path. A path is relative to the root of the
	// fileset, with forward slashes, clean, and valid UTF-8, and no path is inside
	// another one (a path cannot be both a file and a directory).
	Entries map[string]key.Key
}

// Encode writes the canonical bytes of the manifest. It fails when a path or a key
// is not valid.
func (m Manifest) Encode() ([]byte, error) {
	paths := make([]string, 0, len(m.Entries))
	for path, k := range m.Entries {
		if err := checkPath(path); err != nil {
			return nil, merrors.Wrap(err, merrors.WithMessagef("entry %q", path))
		}
		if !k.Valid() {
			return nil, merrors.Errorf("entry %q has a key that is not valid", path)
		}
		paths = append(paths, path)
	}
	slices.Sort(paths) // by the bytes of the UTF-8 paths
	// A path that is the parent of another cannot exist on a filesystem (a file
	// cannot also be a directory), and it must not get a key.
	for _, path := range paths {
		for dir := path; ; {
			i := strings.LastIndexByte(dir, '/')
			if i < 0 {
				break
			}
			dir = dir[:i]
			if _, ok := m.Entries[dir]; ok {
				return nil, merrors.Errorf("entry %q is inside %q, which is also listed (a path cannot be a file and a directory)", path, dir)
			}
		}
	}

	var b bytes.Buffer
	b.WriteString(`{"entries":[`)
	for i, path := range paths {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`{"key":`)
		appendString(&b, m.Entries[path].String())
		b.WriteString(`,"path":`)
		appendString(&b, path)
		b.WriteByte('}')
	}
	b.WriteString(`],"format":`)
	appendString(&b, marker)
	b.WriteByte('}')
	return b.Bytes(), nil
}

// Key is the key of the fileset: the sha256 of the canonical bytes, with the mode
// of a fileset. The domain is n when an entry cannot be recomputed, and d
// otherwise.
func (m Manifest) Key() (key.Key, error) {
	b, err := m.Encode()
	if err != nil {
		return key.Key{}, err
	}
	domain := key.Det
	for _, k := range m.Entries {
		if !k.Deterministic() {
			domain = key.NonDet
		}
	}
	return key.Key{Domain: domain, Mode: key.Fileset, Sum: sha256.Sum256(b)}, nil
}

// document is the JSON shape of a manifest, for decoding.
type document struct {
	Entries []entry `json:"entries"`
	Format  string  `json:"format"`
}

// entry is one file of a manifest, for decoding.
type entry struct {
	Key  string `json:"key"`
	Path string `json:"path"`
}

// Decode reads a manifest. It accepts only the canonical bytes of a manifest: the
// bytes are parsed, the manifest is encoded again, and the two must be identical,
// so whitespace, another order, an unknown field, a different escape or anything
// after the document is an error (and so is a path listed twice).
func Decode(b []byte) (Manifest, error) {
	var doc document
	if err := json.Unmarshal(b, &doc); err != nil {
		return Manifest{}, merrors.Wrap(err, merrors.WithMessagef("the manifest is not a JSON object of the expected shape"))
	}
	if doc.Format != marker {
		return Manifest{}, merrors.Errorf("the manifest is not a %s document (its format field is %q)", marker, doc.Format)
	}
	m := Manifest{Entries: make(map[string]key.Key, len(doc.Entries))}
	for _, e := range doc.Entries {
		k, err := key.Parse(e.Key)
		if err != nil {
			return Manifest{}, merrors.Wrap(err, merrors.WithMessagef("entry %q", e.Path))
		}
		if _, dup := m.Entries[e.Path]; dup {
			return Manifest{}, merrors.Errorf("entry %q is listed twice", e.Path)
		}
		m.Entries[e.Path] = k
	}
	again, err := m.Encode()
	if err != nil {
		return Manifest{}, err
	}
	if !bytes.Equal(again, b) {
		return Manifest{}, merrors.Errorf("the manifest is not in canonical form: it differs from its canonical encoding at byte %d", firstDifference(again, b))
	}
	return m, nil
}

// firstDifference is the index of the first byte where a and b differ.
func firstDifference(a, b []byte) int {
	n := min(len(a), len(b))
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

// checkPath validates the path of an entry: the paths the engine accepts for
// inputs and outputs (relative, forward slashes, no . or .. component, no empty
// component), valid UTF-8 because JSON cannot carry anything else.
func checkPath(path string) error {
	switch {
	case path == "":
		return merrors.Errorf("the path is empty")
	case !utf8.ValidString(path):
		return merrors.Errorf("the path is not valid UTF-8")
	case strings.Contains(path, `\`):
		return merrors.Errorf("the path has a backslash (paths use forward slashes)")
	case path == "." || !fs.ValidPath(path):
		return merrors.Errorf("the path must be relative and clean: no leading or trailing slash, and no empty, . or .. component")
	}
	return nil
}

// appendString writes s as a JSON string with the escapes RFC 8785 requires and
// no others: the quote and the backslash, the control characters (\b \t \n \f \r,
// and \u00xx in lowercase for the rest) and nothing else; a slash and every
// non-ASCII character are written as they are. s must be valid UTF-8.
func appendString(b *bytes.Buffer, s string) {
	const hexDigits = "0123456789abcdef"
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			b.WriteString(`\"`)
		case c == '\\':
			b.WriteString(`\\`)
		case c == '\b':
			b.WriteString(`\b`)
		case c == '\t':
			b.WriteString(`\t`)
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\f':
			b.WriteString(`\f`)
		case c == '\r':
			b.WriteString(`\r`)
		case c < 0x20:
			b.WriteString(`\u00`)
			b.WriteByte(hexDigits[c>>4])
			b.WriteByte(hexDigits[c&0xf])
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
}
