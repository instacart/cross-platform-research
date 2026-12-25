package actionkey

import (
	"crypto/sha256"
	"strconv"

	"github.com/instacart/go-merrors/merrors"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/actioncache"
)

// fetchMarker names what the bytes of the key of a fetch are: the type and the
// version.
const fetchMarker = "fetch-key/v1"

// Fetch is what decides the files that a fetch target gets: the digest of what is
// downloaded and what is done with it. The URL is not part of it: the files are
// the bytes with that digest, whichever mirror gave them, so changing the URL of a
// download whose digest is the same loses nothing that was fetched.
type Fetch struct {
	// SHA256 is the digest that the downloaded bytes must have.
	SHA256 [sha256.Size]byte
	// Format is how the download is unpacked ("tar.gz"), or "" when it is kept as
	// one file.
	Format string
	// Path is the path of the file, when the download is kept as one file, and is
	// then required. It is empty with a Format, and so is Executable.
	Path string
	// Executable is whether that file is an executable.
	Executable bool
}

// Key is the key of the fetch. A mismatch between the Format and the Path is an
// error, as it is a mistake of the caller: an unpacked archive has the paths of its
// entries, so a Path or an Executable with a Format mean nothing, and a download
// that is kept as one file needs the Path it is kept under (the caller makes it, so
// that the key has no need of the URL).
func (f Fetch) Key() (actioncache.ActionKey, error) {
	if f.Format != "" && (f.Path != "" || f.Executable) {
		return actioncache.ActionKey{}, merrors.Errorf("a fetch with the format %q has no path and no executable bit of its own", f.Format)
	}
	if f.Format == "" && f.Path == "" {
		return actioncache.ActionKey{}, merrors.Errorf("a fetch with no format needs the path to keep the file under")
	}
	w := newWriter(fetchMarker)
	w.field(string(f.SHA256[:]))
	w.field(f.Format)
	w.field(f.Path)
	w.field(strconv.FormatBool(f.Executable))
	return w.key(), nil
}
