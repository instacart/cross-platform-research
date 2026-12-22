// Package store keeps the content of files by key: the bytes a key names, found
// again from the key alone.
//
// The Store is only bytes by key and answers "not found". Getting a missing
// blob back by running the target that made it (the label of the key) is the job
// of the code above it, which has the label.
package store

import (
	"io"

	"github.com/instacart/go-merrors/merrors"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
)

// ErrNotFound is what Open reports for a key that is not in the store.
var ErrNotFound = merrors.NewSentinel("not in the store")

// Store keeps the bytes of the blobs, by key. A blob is the bytes of a file, or
// the bytes of a manifest (the key of a fileset is the sha256 of its manifest).
type Store interface {
	// Put stores the bytes read from r under k. The sha256 of the bytes must be
	// the sum of k, or Put fails and stores nothing. Storing what is already there
	// is not an error.
	Put(k key.Key, r io.Reader) error
	// Add stores the bytes read from r as a blob with the mode (a file, an
	// executable or a fileset) and returns its key, made from the bytes: in the
	// domain d, with their sha256. It is Put for the caller that does not know the
	// key yet, and reads the bytes once. Storing what is already there is not an
	// error.
	Add(r io.Reader, mode key.Mode) (key.Key, error)
	// Open returns the bytes of k, which the caller closes, or an error that
	// matches ErrNotFound.
	Open(k key.Key) (io.ReadCloser, error)
	// Has says whether Open would find k.
	Has(k key.Key) (bool, error)
}
