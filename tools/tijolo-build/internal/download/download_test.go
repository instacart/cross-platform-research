//go:build !notest

package download

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// body is the bytes that the test servers have.
var body = strings.Repeat("the bytes of a download, ", 400)

// digestOf is the digest of s.
func digestOf(s string) Digest { return Digest(sha256.Sum256([]byte(s))) }

// server is a test server that answers a request with a handler, and remembers
// the Range header of each request.
type server struct {
	*httptest.Server
	mu     sync.Mutex
	ranges []string
}

// addr is the address s as a URL.
func addr(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	require.NoError(t, err)
	return u
}

// serve starts a server that answers with handler (the one that serves body, with
// ranges, when it is nil).
func serve(t *testing.T, handler http.HandlerFunc) *server {
	t.Helper()
	s := &server{}
	if handler == nil {
		handler = func(w http.ResponseWriter, r *http.Request) {
			http.ServeContent(w, r, "download", time.Time{}, strings.NewReader(body))
		}
	}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.ranges = append(s.ranges, r.Header.Get("Range"))
		s.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

// asked is the Range header of each request the server got, in order ("" for none).
func (s *server) asked() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.ranges...)
}

// fileWith is an open file that holds content.
func fileWith(t *testing.T, content string) *os.File {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "download-*")
	require.NoError(t, err)
	_, err = f.WriteString(content)
	require.NoError(t, err)
	t.Cleanup(func() { f.Close() })
	return f
}

// held is what f holds.
func held(t *testing.T, f *os.File) string {
	t.Helper()
	b, err := os.ReadFile(f.Name())
	require.NoError(t, err)
	return string(b)
}

// flaky is a file where a step fails: the nth seek, a truncate, or a read.
type flaky struct {
	File
	seeks        int
	failSeek     int
	failTruncate bool
	failRead     bool
}

func (f *flaky) Seek(off int64, whence int) (int64, error) {
	f.seeks++
	if f.seeks == f.failSeek {
		return 0, errors.New("disk trouble")
	}
	return f.File.Seek(off, whence)
}

func (f *flaky) Truncate(size int64) error {
	if f.failTruncate {
		return errors.New("disk trouble")
	}
	return f.File.Truncate(size)
}

func (f *flaky) Read(p []byte) (int, error) {
	if f.failRead {
		return 0, errors.New("disk trouble")
	}
	return f.File.Read(p)
}

func TestDownload(t *testing.T) {
	ctx := context.Background()
	want := digestOf(body)

	t.Run("Get", func(t *testing.T) {
		t.Run("an empty file gets the whole body", func(t *testing.T) {
			s := serve(t, nil)
			f := fileWith(t, "")

			err := Get(ctx, s.Client(), addr(t, s.URL), f, want)

			require.NoError(t, err)
			assert.Equal(t, body, held(t, f))
			assert.Equal(t, []string{""}, s.asked())
		})

		t.Run("a file that has the digest already is not downloaded again", func(t *testing.T) {
			s := serve(t, nil)
			f := fileWith(t, body)

			err := Get(ctx, s.Client(), addr(t, s.URL), f, want)

			require.NoError(t, err)
			assert.Empty(t, s.asked())
		})

		t.Run("a part of the body is continued", func(t *testing.T) {
			s := serve(t, nil)
			f := fileWith(t, body[:1500])

			err := Get(ctx, s.Client(), addr(t, s.URL), f, want)

			require.NoError(t, err)
			assert.Equal(t, body, held(t, f))
			assert.Equal(t, []string{"bytes=1500-"}, s.asked())
		})

		t.Run("a part with wrong bytes is downloaded again from the start", func(t *testing.T) {
			s := serve(t, nil)
			f := fileWith(t, strings.Repeat("x", 1500))

			err := Get(ctx, s.Client(), addr(t, s.URL), f, want)

			require.NoError(t, err)
			assert.Equal(t, body, held(t, f))
			assert.Equal(t, []string{"bytes=1500-", ""}, s.asked())
		})

		t.Run("a server that gives the whole body to a range request replaces the file", func(t *testing.T) {
			s := serve(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) })
			f := fileWith(t, body[:1500])

			err := Get(ctx, s.Client(), addr(t, s.URL), f, want)

			require.NoError(t, err)
			assert.Equal(t, body, held(t, f))
			assert.Equal(t, []string{"bytes=1500-"}, s.asked())
		})

		t.Run("a file that is longer than the body is downloaded again from the start", func(t *testing.T) {
			s := serve(t, nil)
			f := fileWith(t, body+"more")

			err := Get(ctx, s.Client(), addr(t, s.URL), f, want)

			require.NoError(t, err)
			assert.Equal(t, body, held(t, f))
			assert.Equal(t, []string{"bytes=10004-", ""}, s.asked())
		})

		t.Run("a server that gives the whole wrong body to a range request is asked once", func(t *testing.T) {
			s := serve(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "not what was declared") })
			f := fileWith(t, body[:100])

			err := Get(ctx, s.Client(), addr(t, s.URL), f, want)

			require.Error(t, err)
			assert.ErrorContains(t, err, "the declared one is "+want.String())
			assert.Equal(t, []string{"bytes=100-"}, s.asked(), "the same body would come again")
		})

		t.Run("a body with another digest is an error that shows both", func(t *testing.T) {
			s := serve(t, nil)
			f := fileWith(t, "")
			other := digestOf("something else")

			err := Get(ctx, s.Client(), addr(t, s.URL), f, other)

			require.Error(t, err)
			assert.ErrorContains(t, err, "has the sha256 "+want.String())
			assert.ErrorContains(t, err, "the declared one is "+other.String())
			assert.Equal(t, body, held(t, f), "what the server gave stays")
		})

		t.Run("a try that stops in the middle is continued by the next", func(t *testing.T) {
			var broken atomic.Bool
			broken.Store(true)
			s := serve(t, func(w http.ResponseWriter, r *http.Request) {
				if broken.Load() {
					w.Header().Set("Content-Length", "10000")
					io.WriteString(w, body[:700])
					return
				}
				http.ServeContent(w, r, "download", time.Time{}, strings.NewReader(body))
			})
			f := fileWith(t, "")

			err := Get(ctx, s.Client(), addr(t, s.URL), f, want)
			require.Error(t, err)
			assert.ErrorContains(t, err, "cannot copy the body")
			assert.Equal(t, body[:700], held(t, f))

			broken.Store(false)
			require.NoError(t, Get(ctx, s.Client(), addr(t, s.URL), f, want))
			assert.Equal(t, body, held(t, f))
			assert.Equal(t, []string{"", "bytes=700-"}, s.asked())
		})

		t.Run("an answer that is not a body is an error", func(t *testing.T) {
			s := serve(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })

			for name, content := range map[string]string{"an empty file": "", "a part": body[:100]} {
				t.Run(name, func(t *testing.T) {
					err := Get(ctx, s.Client(), addr(t, s.URL), fileWith(t, content), want)

					require.Error(t, err)
					assert.ErrorContains(t, err, "answered 404 Not Found")
				})
			}
		})

		t.Run("a range that the server answers from another byte is asked again without it", func(t *testing.T) {
			for _, header := range []string{"bytes 0-99/100", "bytes 5", "bytes x-99/100", "items 100-199/200", ""} {
				t.Run(header, func(t *testing.T) {
					s := serve(t, func(w http.ResponseWriter, r *http.Request) {
						if r.Header.Get("Range") != "" {
							w.Header().Set("Content-Range", header)
							w.WriteHeader(http.StatusPartialContent)
							return
						}
						io.WriteString(w, body)
					})
					f := fileWith(t, body[:100])

					err := Get(ctx, s.Client(), addr(t, s.URL), f, want)

					require.NoError(t, err)
					assert.Equal(t, body, held(t, f))
					assert.Equal(t, []string{"bytes=100-", ""}, s.asked())
				})
			}
		})

		t.Run("a server that rejects the range is asked again without it", func(t *testing.T) {
			for _, status := range []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotImplemented, http.StatusServiceUnavailable} {
				t.Run(http.StatusText(status), func(t *testing.T) {
					s := serve(t, func(w http.ResponseWriter, r *http.Request) {
						if r.Header.Get("Range") != "" {
							w.WriteHeader(status)
							return
						}
						io.WriteString(w, body)
					})
					f := fileWith(t, body[:100])

					err := Get(ctx, s.Client(), addr(t, s.URL), f, want)

					require.NoError(t, err)
					assert.Equal(t, body, held(t, f))
					assert.Equal(t, []string{"bytes=100-", ""}, s.asked())
				})
			}
		})

		t.Run("a server that rejects the range and the whole body is an error", func(t *testing.T) {
			s := serve(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) })

			err := Get(ctx, s.Client(), addr(t, s.URL), fileWith(t, body[:100]), want)

			require.Error(t, err)
			assert.ErrorContains(t, err, "answered 403 Forbidden")
			assert.Equal(t, []string{"bytes=100-", ""}, s.asked())
		})

		t.Run("a partial answer to a request for the whole body is an error", func(t *testing.T) {
			s := serve(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusPartialContent) })

			err := Get(ctx, s.Client(), addr(t, s.URL), fileWith(t, ""), want)

			require.Error(t, err)
			assert.ErrorContains(t, err, "answered 206 Partial Content")
		})

		t.Run("a context that is done stops it", func(t *testing.T) {
			s := serve(t, nil)
			done, cancel := context.WithCancel(ctx)
			cancel()

			err := Get(done, s.Client(), addr(t, s.URL), fileWith(t, ""), want)

			require.Error(t, err)
			assert.ErrorIs(t, err, context.Canceled)
			assert.ErrorContains(t, err, "cannot get")
		})

		t.Run("the messages of the errors do not have the password of the address", func(t *testing.T) {
			s := serve(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) })
			withPassword := addr(t, s.URL)
			withPassword.User = url.UserPassword("user", "secret")

			err := Get(ctx, s.Client(), withPassword, fileWith(t, ""), want)

			require.Error(t, err)
			assert.ErrorContains(t, err, "xxxxx@")
			assert.NotContains(t, err.Error(), "secret")
		})

		t.Run("a file that fails is an error that says which step", func(t *testing.T) {
			for name, c := range map[string]struct {
				content, step string
				f             func(File) *flaky
			}{
				"the first look at it":         {"", "go to the start of the file to hash it", func(f File) *flaky { return &flaky{File: f, failSeek: 1} }},
				"reading it":                   {"abc", "read the file to hash it", func(f File) *flaky { return &flaky{File: f, failRead: true} }},
				"the look after a continued":   {body[:100], "go to the start of the file to hash it", func(f File) *flaky { return &flaky{File: f, failSeek: 3} }},
				"the look after a restart":     {strings.Repeat("x", 100), "go to the start of the file to hash it", func(f File) *flaky { return &flaky{File: f, failSeek: 5} }},
				"moving to where it continues": {body[:100], "go to where the body goes in the file", func(f File) *flaky { return &flaky{File: f, failSeek: 2} }},
				"cutting it":                   {"", "cut the file to where the body goes", func(f File) *flaky { return &flaky{File: f, failTruncate: true} }},
			} {
				t.Run(name, func(t *testing.T) {
					s := serve(t, nil)

					err := Get(ctx, s.Client(), addr(t, s.URL), c.f(fileWith(t, c.content)), want)

					require.Error(t, err)
					assert.ErrorContains(t, err, c.step)
					assert.ErrorContains(t, err, "disk trouble")
				})
			}
		})
	})
}
