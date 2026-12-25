// Package download gets the bytes of a URL into a file and checks their digest,
// continuing what an earlier try left in the file.
package download

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/instacart/go-merrors/merrors"
)

// Digest is a sha256.
type Digest [sha256.Size]byte

// String is the digest in hexadecimal.
func (d Digest) String() string { return fmt.Sprintf("%x", d[:]) }

// File is the file that holds the bytes: what an *os.File opened for reading and
// writing is.
type File interface {
	io.ReadWriteSeeker
	Truncate(size int64) error
}

// Get makes f hold the bytes of url, whose sha256 must be want, and fails when
// what the server gives has another digest.
//
// What f holds when Get starts is what an earlier try left, and is not trusted:
//
//  1. If the bytes in f have the digest already, nothing is downloaded.
//  2. If f is not empty, the rest is asked of the server (a Range request from
//     the size of f) and the whole file is hashed again. A server that does not
//     answer a range gives the whole body, which replaces what f holds, and a
//     wrong digest is then the end: asking again would give the same body.
//  3. If the digest is still wrong, the whole body is downloaded to f, which it
//     replaces, and hashed.
//  4. If it is wrong again, the error shows both digests, and f holds what the
//     server gave.
//
// A try that stops in the middle (the connection drops, ctx is done) is an error
// that leaves what was written in f, so that the next try can continue it.
func Get(ctx context.Context, client *http.Client, url string, f File, want Digest) error {
	sum, size, err := sumOf(f)
	if err != nil {
		return err
	}
	if size > 0 {
		if sum == want {
			return nil
		}
		fromStart, err := fetch(ctx, client, url, f, size)
		if err != nil {
			return err
		}
		if sum, _, err = sumOf(f); err != nil {
			return err
		}
		if sum == want {
			return nil
		}
		if fromStart {
			// The server gave the whole body: another try would give the same.
			return mismatch(url, sum, want)
		}
	}
	if _, err := fetch(ctx, client, url, f, 0); err != nil {
		return err
	}
	if sum, _, err = sumOf(f); err != nil {
		return err
	}
	if sum != want {
		return mismatch(url, sum, want)
	}
	return nil
}

// mismatch is the error of a body that has another digest than the declared one.
func mismatch(url string, got, want Digest) error {
	return merrors.Errorf("%s has the sha256 %s, and the declared one is %s", url, got, want)
}

// sumOf is the sha256 and the size of what f holds.
func sumOf(f File) (Digest, int64, error) {
	var d Digest
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return d, 0, merrors.Wrap(err, merrors.WithMessage("cannot go to the start of the file to hash it"))
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return d, 0, merrors.Wrap(err, merrors.WithMessage("cannot read the file to hash it"))
	}
	copy(d[:], h.Sum(nil))
	return d, n, nil
}

// fetch writes the body of url to f from the byte offset on, which is the size of
// f (or 0). f is cut to offset before the body is written, so what comes after
// offset is the body and nothing else: with a range that is the size of f already
// (nothing is cut), and with a body that comes from the start (the server did not
// answer the range, or offset is 0) it is the whole file, which the body replaces.
// An answer that gives no body to write (a 416) leaves f as it is.
func fetch(ctx context.Context, client *http.Client, url string, f File, offset int64) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false, merrors.Wrap(err, merrors.WithMessagef("cannot ask for %s", url))
	}
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, merrors.Wrap(err, merrors.WithMessagef("cannot get %s", url))
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && offset > 0:
		// f is not a part of what the server has (it is as long, or longer): the
		// digest says what to do next.
		return false, nil
	case resp.StatusCode == http.StatusPartialContent && offset > 0:
		if start, ok := rangeStart(resp.Header.Get("Content-Range")); !ok || start != offset {
			return false, merrors.Errorf("%s answered %q to a request for bytes from %d", url, resp.Header.Get("Content-Range"), offset)
		}
	case resp.StatusCode == http.StatusOK:
		offset = 0
	default:
		return false, merrors.Errorf("%s answered %s", url, resp.Status)
	}
	if err := f.Truncate(offset); err != nil {
		return false, merrors.Wrap(err, merrors.WithMessage("cannot cut the file to where the body goes"))
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return false, merrors.Wrap(err, merrors.WithMessage("cannot go to where the body goes in the file"))
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		return false, merrors.Wrap(err, merrors.WithMessagef("cannot copy the body of %s", url))
	}
	return offset == 0, nil
}

// rangeStart is the first byte of a Content-Range header ("bytes 100-199/200").
func rangeStart(header string) (int64, bool) {
	rest, ok := strings.CutPrefix(header, "bytes ")
	if !ok {
		return 0, false
	}
	first, _, ok := strings.Cut(rest, "-")
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseInt(first, 10, 64)
	return n, err == nil
}
