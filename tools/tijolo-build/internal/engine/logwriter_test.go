//go:build !notest

package engine

import (
	"bytes"
	"strings"
	"sync"
	"testing"

	"github.com/instacart/go-merrors/merrors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// failingWriter fails every write.
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, merrors.New("disk full") }

// lineWriter records each Write as one entry.
type lineWriter struct{ writes []string }

func (l *lineWriter) Write(p []byte) (int, error) {
	l.writes = append(l.writes, string(p))
	return len(p), nil
}

func TestLogWriter(t *testing.T) {
	prefixer := func(w interface{ Write([]byte) (int, error) }) *linePrefixer {
		return newLinePrefixer(w, "t | ", &sync.Mutex{})
	}

	t.Run("every line gets the prefix, whole lines are written at once", func(t *testing.T) {
		var out lineWriter
		l := prefixer(&out)

		n, err := l.Write([]byte("one\ntwo\n"))

		require.NoError(t, err)
		assert.Equal(t, 8, n)
		assert.Equal(t, []string{"t | one\n", "t | two\n"}, out.writes)
	})

	t.Run("a line written in pieces is held back until it is complete", func(t *testing.T) {
		var out bytes.Buffer
		l := prefixer(&out)

		_, err := l.Write([]byte("par"))
		require.NoError(t, err)
		assert.Empty(t, out.String())
		_, err = l.Write([]byte("tial\nnext"))
		require.NoError(t, err)

		assert.Equal(t, "t | partial\n", out.String())
	})

	t.Run("an empty line keeps its prefix", func(t *testing.T) {
		var out bytes.Buffer
		l := prefixer(&out)

		_, err := l.Write([]byte("\n"))

		require.NoError(t, err)
		assert.Equal(t, "t | \n", out.String())
	})

	t.Run("flush writes a last line that has no newline, and only once", func(t *testing.T) {
		var out bytes.Buffer
		l := prefixer(&out)
		_, err := l.Write([]byte("no newline"))
		require.NoError(t, err)

		require.NoError(t, l.Flush())
		require.NoError(t, l.Flush())

		assert.Equal(t, "t | no newline\n", out.String())
	})

	t.Run("flush with nothing held back writes nothing", func(t *testing.T) {
		var out bytes.Buffer
		l := prefixer(&out)

		require.NoError(t, l.Flush())

		assert.Empty(t, out.String())
	})

	t.Run("a line longer than the limit is written in pieces, so memory stays bounded", func(t *testing.T) {
		var out lineWriter
		l := prefixer(&out)

		_, err := l.Write([]byte(strings.Repeat("x", maxLogLine+10)))
		require.NoError(t, err)
		require.Len(t, out.writes, 1)
		assert.Equal(t, "t | "+strings.Repeat("x", maxLogLine)+"\n", out.writes[0])

		require.NoError(t, l.Flush())
		require.Len(t, out.writes, 2)
		assert.Equal(t, "t | "+strings.Repeat("x", 10)+"\n", out.writes[1])
	})

	t.Run("prefixers that share a mutex can share a writer that is not safe for concurrent use", func(t *testing.T) {
		var out bytes.Buffer
		var mu sync.Mutex
		a, b := newLinePrefixer(&out, "a | ", &mu), newLinePrefixer(&out, "b | ", &mu)

		var wg sync.WaitGroup
		for _, l := range []*linePrefixer{a, b} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range 200 {
					_, _ = l.Write([]byte("line\n"))
				}
			}()
		}
		wg.Wait()

		lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
		require.Len(t, lines, 400)
		for _, line := range lines {
			assert.Contains(t, []string{"a | line", "b | line"}, line)
		}
	})

	t.Run("a failing writer is reported by flush, and write keeps accepting what the command prints", func(t *testing.T) {
		l := prefixer(failingWriter{})

		n, err := l.Write([]byte("line\nmore\n"))
		require.NoError(t, err)
		assert.Equal(t, 10, n)
		_, err = l.Write([]byte("partial"))
		require.NoError(t, err)

		err = l.Flush()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot write the log of a target")
		assert.Contains(t, err.Error(), "disk full")
	})

	t.Run("after the first failure nothing more is written", func(t *testing.T) {
		w := &failAfter{ok: 1}
		l := prefixer(w)

		_, _ = l.Write([]byte("one\ntwo\nthree\n"))

		assert.Equal(t, 2, w.calls, "one good write, the failing one, and no more")
		require.Error(t, l.Flush())
	})
}

// failAfter lets ok writes through and then fails, counting the calls.
type failAfter struct{ ok, calls int }

func (f *failAfter) Write(p []byte) (int, error) {
	f.calls++
	if f.calls > f.ok {
		return 0, merrors.New("disk full")
	}
	return len(p), nil
}
