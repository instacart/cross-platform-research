// Package actionkey makes the keys of the action cache: the key of an action is
// a sha256 of everything that decides what a command produces, so that two
// actions with the same key produce the same outputs, and the key of a fetch is
// the digest of a download and what is done with it (see Fetch).
//
// A key is the sha256 of the fields written one after another, each as its
// length and its bytes, so no two different sets of fields write the same bytes,
// and a marker that comes first keeps the kinds of key apart. The bytes are not a
// document anyone reads, and they are not meant to be decoded.
package actionkey

import (
	"crypto/sha256"
	"encoding/binary"
	"hash"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/actioncache"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
)

// marker names what the bytes of the key are: the type and the version. A change
// to what goes into the key, or to how it is written, changes it.
const marker = "action-key/v1"

// Action is what decides the result of a command.
type Action struct {
	// Kind is the kind of the target: how the command is run.
	Kind string
	// Command is the text of the command.
	Command string
	// Outputs are the paths the command is expected to produce, relative to the
	// worktree. Their order and repeats do not matter.
	Outputs []string
	// Env is the environment of the command, as a list of "KEY=value" strings.
	// Only the last value of each name counts, and the order does not matter.
	Env []string
	// Inputs is the key of the fileset of everything in the worktree when the
	// command starts. A fileset has files only, which is all there is to see: no
	// directory is made in a worktree unless a file needs it.
	Inputs key.Key
}

// Key is the key of the action.
func (a Action) Key() actioncache.ActionKey {
	w := newWriter(marker)
	w.field(a.Kind)
	w.field(a.Command)
	w.list(set(a.Outputs))
	w.list(environment(a.Env))
	w.field(a.Inputs.String())
	return w.key()
}

// writer writes the fields of a key one after another, each as its length and
// its bytes, which is what keeps two different lists of fields from writing the
// same bytes.
type writer struct{ h hash.Hash }

// newWriter starts the bytes of a key with the marker, which names what the key
// is and its version.
func newWriter(marker string) writer {
	w := writer{sha256.New()}
	w.field(marker)
	return w
}

// field writes one field.
func (w writer) field(s string) {
	var n [binary.MaxVarintLen64]byte
	w.h.Write(n[:binary.PutUvarint(n[:], uint64(len(s)))])
	_, _ = io.WriteString(w.h, s)
}

// list writes a list: the number of items, and each item as a field.
func (w writer) list(items []string) {
	w.field(strconv.Itoa(len(items)))
	for _, s := range items {
		w.field(s)
	}
}

// key is the key that the fields written so far make.
func (w writer) key() actioncache.ActionKey { return actioncache.ActionKey(w.h.Sum(nil)) }

// set is items sorted, without repeats.
func set(items []string) []string {
	out := slices.Clone(items)
	slices.Sort(out)
	return slices.Compact(out)
}

// environment is env as the command sees it: one entry for each name, the last
// one given, sorted. An entry with no "=" is its own name.
func environment(env []string) []string {
	last := make(map[string]string, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		last[name] = kv
	}
	out := make([]string, 0, len(last))
	for _, kv := range last {
		out = append(out, kv)
	}
	slices.Sort(out)
	return out
}
