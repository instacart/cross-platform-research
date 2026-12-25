// Package actioncache remembers what an action produced: from the key of an
// action (a sha256 of everything that decides its result) to the key of the
// fileset of its outputs.
//
// It only stores and finds records. What goes into the key of an action, and
// whether the outputs are still in the store, is for the code above it.
package actioncache

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/instacart/go-merrors/merrors"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
)

// ErrNotFound is what Get reports for an action that has no record, or whose
// record is in a format this version does not know.
var ErrNotFound = merrors.NewSentinel("no record of the action")

// ActionKey identifies an action: a sha256 of what decides its result.
type ActionKey [sha256.Size]byte

// String is the key in lowercase hex.
func (a ActionKey) String() string { return hex.EncodeToString(a[:]) }

// Result is what is remembered about an action that succeeded.
type Result struct {
	// Outputs is the key of the fileset of the outputs of the action (a key with
	// the mode 040000): the manifest of its files, which is a blob in the store.
	Outputs key.Key
}

// ActionCache keeps the results of actions by action key.
type ActionCache interface {
	// Get returns the result recorded for a, or an error that matches ErrNotFound.
	Get(a ActionKey) (Result, error)
	// Put records the result for a, replacing the one that was there: the last
	// writer wins.
	Put(a ActionKey, r Result) error
}
