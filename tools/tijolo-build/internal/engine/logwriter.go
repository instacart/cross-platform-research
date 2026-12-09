package engine

import (
	"bytes"
	"io"
	"sync"

	"github.com/instacart/go-merrors/merrors"
)

// maxLogLine is the longest line a linePrefixer holds back waiting for a
// newline. A longer one (binary output, a progress bar redrawn with \r) is
// written out in pieces of this size, each as a line of its own, so that
// memory stays bounded and the output keeps appearing.
const maxLogLine = 64 << 10

// linePrefixer is a writer that puts a prefix at the start of every line it
// passes on, so that the output of several targets can be told apart. It
// passes on whole lines (one Write to w per line). A last line without a
// newline is held back until more arrives or Flush is called.
//
// The prefixers that write to the same w must be given the same mutex: it
// serializes their writes, so the lines never mix and w does not have to be
// safe for concurrent use (the output and error streams of one command are
// written from two goroutines, and may be the same writer).
//
// The command is never stopped for a log that cannot be written: the first
// error from w is kept, nothing more is written, Write keeps accepting what
// the command prints and Flush reports the error when the command is over.
type linePrefixer struct {
	mu      *sync.Mutex
	w       io.Writer
	prefix  string
	partial []byte
	err     error
}

func newLinePrefixer(w io.Writer, prefix string, mu *sync.Mutex) *linePrefixer {
	return &linePrefixer{mu: mu, w: w, prefix: prefix}
}

// Write always accepts all of p.
func (l *linePrefixer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	rest := p
	for {
		i := bytes.IndexByte(rest, '\n')
		if i < 0 {
			l.partial = append(l.partial, rest...)
			for len(l.partial) >= maxLogLine {
				l.emit(l.partial[:maxLogLine], true)
				l.partial = append(l.partial[:0], l.partial[maxLogLine:]...)
			}
			return len(p), nil
		}
		l.emit(append(l.partial, rest[:i+1]...), false)
		l.partial = l.partial[:0]
		rest = rest[i+1:]
	}
}

// emit writes a line with the prefix, adding a newline when asked to.
func (l *linePrefixer) emit(line []byte, addNewline bool) {
	if l.err != nil {
		return
	}
	out := append([]byte(l.prefix), line...)
	if addNewline {
		out = append(out, '\n')
	}
	if _, err := l.w.Write(out); err != nil {
		l.err = merrors.Wrap(err, merrors.WithMessage("cannot write the log of a target"))
	}
}

// Flush writes the last line if it has no newline, adding one, and returns
// the first error that writing the log had.
func (l *linePrefixer) Flush() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.partial) > 0 {
		l.emit(l.partial, true)
		l.partial = l.partial[:0]
	}
	return l.err
}
