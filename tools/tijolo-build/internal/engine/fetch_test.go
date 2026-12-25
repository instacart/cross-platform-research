//go:build !notest

package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	. "github.com/instacart/go-testsetup/testsetup"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/actioncache"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/actionkey"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/download"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/store"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/tmputil"
)

// brokenActions is an action cache that cannot be read.
type brokenActions struct{ actioncache.ActionCache }

func (brokenActions) Get(actioncache.ActionKey) (actioncache.Result, error) {
	return actioncache.Result{}, errors.New("the records cannot be read")
}

func TestFetch(t *testing.T) {
	body := strings.Repeat("a toolchain, ", 200)
	sum := sha256.Sum256([]byte(body))
	digest := hex.EncodeToString(sum[:])
	tempDir := Let(t, func(t *testing.T) string { return t.TempDir() })
	// requests are the Range headers of the requests the server got ("" for none).
	var mu sync.Mutex
	var requests []string
	server := Let(t, func(t *testing.T) *httptest.Server {
		mu.Lock()
		requests = nil
		mu.Unlock()
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			requests = append(requests, r.Header.Get("Range"))
			mu.Unlock()
			http.ServeContent(w, r, "tool", time.Time{}, strings.NewReader(body))
		}))
		t.Cleanup(s.Close)
		return s
	})
	asked := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), requests...)
	}
	specOf := func() *fetchSpec {
		return &fetchSpec{Base: Base{Name: "go", Kind: "fetch"}, URL: server().URL + "/tool", SHA256: digest, Path: "bin/tool"}
	}
	target := func(t *testing.T, spec *fetchSpec) Target {
		t.Helper()
		target := Target{Name: "go", Kind: "fetch", Spec: spec}
		require.NoError(t, prepareFetch(target))
		return target
	}
	options := func() Options {
		return Options{Dir: tempDir(), TempDir: tempDir(), Stderr: io.Discard}
	}
	actionOf := func(t *testing.T, spec *fetchSpec) actioncache.ActionKey {
		t.Helper()
		require.NoError(t, prepareFetch(Target{Name: "go", Kind: "fetch", Spec: spec}))
		return spec.action
	}
	downloads := func() string { return filepath.Join(tempDir(), "cache", "downloads") }

	t.Run("prepareFetch", func(t *testing.T) {
		for name, c := range map[string]struct {
			change func(*fetchSpec)
			want   string
		}{
			"no url":                           {func(s *fetchSpec) { s.URL = "" }, "needs url"},
			"a url that is not one":            {func(s *fetchSpec) { s.URL = "http://[" }, `url "http://[" must be an http or https address`},
			"another scheme":                   {func(s *fetchSpec) { s.URL = "ftp://example.com/x" }, "must be an http or https address"},
			"no host":                          {func(s *fetchSpec) { s.URL = "https:///x" }, "must be an http or https address"},
			"no sha256":                        {func(s *fetchSpec) { s.SHA256 = "" }, "needs sha256"},
			"a short sha256":                   {func(s *fetchSpec) { s.SHA256 = "abcd" }, "must be 64 hexadecimal digits"},
			"a sha256 that is not hexadecimal": {func(s *fetchSpec) { s.SHA256 = strings.Repeat("z", 64) }, "must be 64 hexadecimal digits"},
			"no path":                          {func(s *fetchSpec) { s.Path = "" }, "needs the path to keep it under"},
			"a path outside":                   {func(s *fetchSpec) { s.Path = "../tool" }, `path entry "../tool" must be a relative path`},
		} {
			t.Run(name, func(t *testing.T) {
				RunSetup(t)
				spec := specOf()
				c.change(spec)

				err := prepareFetch(Target{Name: "go", Kind: "fetch", Spec: spec})

				require.Error(t, err)
				assert.ErrorContains(t, err, c.want)
				assert.Equal(t, actioncache.ActionKey{}, spec.action, "a spec that is rejected is left as it was")
			})
		}

		t.Run("a good spec has its digest read", func(t *testing.T) {
			RunSetup(t)
			spec := specOf()

			require.NoError(t, prepareFetch(Target{Name: "go", Kind: "fetch", Spec: spec}))

			assert.Equal(t, download.Digest(sum), spec.digest)
			assert.Equal(t, []string{"bin/tool"}, spec.outputs())
			want, err := actionkey.Fetch{SHA256: sum, Path: "bin/tool"}.Key()
			require.NoError(t, err)
			assert.Equal(t, want, spec.action, "the key of the action is made once")
		})
	})

	t.Run("runFetch", func(t *testing.T) {
		t.Run("the file is downloaded and kept in the store", func(t *testing.T) {
			RunSetup(t)
			spec := specOf()

			m, err := inRunDirKey(context.Background(), options(), target(t, spec))

			require.NoError(t, err)
			require.Len(t, m.Entries, 1)
			k := m.Entries["bin/tool"]
			assert.False(t, k.Mode.IsExecutable())
			r, err := store.NewFiles(filepath.Join(tempDir(), "cache", "store")).Open(k)
			require.NoError(t, err)
			defer r.Close()
			got, err := io.ReadAll(r)
			require.NoError(t, err)
			assert.Equal(t, body, string(got))
			assert.Equal(t, []string{""}, asked())
			assert.NoDirExists(t, filepath.Join(downloads(), actionOf(t, spec).String()+".d"))
			assert.NoFileExists(t, filepath.Join(tempDir(), "tj-out"), "nothing is copied to tj-out")
		})

		t.Run("an executable is kept as one", func(t *testing.T) {
			RunSetup(t)
			spec := specOf()
			spec.Executable = true

			m, err := inRunDirKey(context.Background(), options(), target(t, spec))

			require.NoError(t, err)
			assert.True(t, m.Entries["bin/tool"].Mode.IsExecutable())
		})

		t.Run("a file that was fetched is not downloaded again, whatever the url", func(t *testing.T) {
			RunSetup(t)
			spec := specOf()
			first, err := inRunDirKey(context.Background(), options(), target(t, spec))
			require.NoError(t, err)
			again := specOf()
			again.URL = "http://127.0.0.1:1/another/mirror" // nothing listens there

			second, err := inRunDirKey(context.Background(), options(), target(t, again))

			require.NoError(t, err)
			assert.Equal(t, first, second)
			assert.Equal(t, []string{""}, asked())
		})

		t.Run("a download that was cut off is continued, and is gone when it is done", func(t *testing.T) {
			RunSetup(t)
			spec := specOf()
			dir := filepath.Join(downloads(), actionOf(t, spec).String()+".d")
			require.NoError(t, os.MkdirAll(dir, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "download"), []byte(body[:1000]), 0o644))

			m, err := inRunDirKey(context.Background(), options(), target(t, spec))

			require.NoError(t, err)
			assert.Len(t, m.Entries, 1)
			assert.Equal(t, []string{"bytes=1000-"}, asked())
			assert.NoDirExists(t, dir)
		})

		t.Run("a body with another digest is an error, and nothing is recorded", func(t *testing.T) {
			RunSetup(t)
			spec := specOf()
			spec.SHA256 = strings.Repeat("0", 64)

			_, err := inRunDirKey(context.Background(), options(), target(t, spec))

			require.Error(t, err)
			assert.ErrorContains(t, err, "target go")
			assert.ErrorContains(t, err, "cannot download "+spec.URL)
			assert.ErrorContains(t, err, "the declared one is "+spec.SHA256)
			_, err = actioncache.NewFiles(filepath.Join(tempDir(), "cache", "actions")).Get(actionOf(t, spec))
			assert.ErrorIs(t, err, actioncache.ErrNotFound)
		})

		t.Run("a tj that finds the download locked waits for it, and finds the file when the lock is free", func(t *testing.T) {
			RunSetup(t)
			spec := specOf()
			held, release := make(chan struct{}), make(chan struct{})
			holder := make(chan error, 1)
			tg := target(t, spec) // made here: the goroutines only read the spec
			lock := spec.action.String()
			go func() {
				// The tj that has the lock downloads the file, as runFetch would.
				holder <- tmputil.WriteNamed(context.Background(), downloads(), lock, time.Millisecond, nil,
					func(io.Writer) error { return nil },
					func(lockFile string) error {
						close(held)
						<-release
						c := openCache(filepath.Join(tempDir(), "cache"), useActions, io.Discard, time.Now())
						_, err := fetchFile(context.Background(), io.Discard, "go", c, spec, spec.action, stagingOf(lockFile))
						return err
					})
			}()
			<-held
			var stderr lockedBuffer
			o := options()
			o.Stderr = &stderr
			done := make(chan error, 1)
			go func() {
				_, err := inRunDirKey(context.Background(), o, tg)
				done <- err
			}()
			require.Eventually(t, func() bool { return strings.Contains(stderr.String(), "waiting for another tj") }, 5*time.Second, time.Millisecond)

			close(release)

			require.NoError(t, <-holder)
			require.NoError(t, <-done)
			assert.Contains(t, stderr.String(), "tj: target go: waiting for another tj to finish downloading the same file\n")
			assert.NotContains(t, stderr.String(), "downloading http", "the file was there when the lock was free")
			assert.Equal(t, []string{""}, asked(), "only the tj that had the lock downloaded")
		})

		t.Run("it says that it downloads, and not the password of the address", func(t *testing.T) {
			RunSetup(t)
			spec := specOf()
			spec.URL = strings.Replace(server().URL, "http://", "http://user:secret@", 1) + "/tool"
			var stderr lockedBuffer
			o := options()
			o.Stderr = &stderr

			_, err := inRunDirKey(context.Background(), o, target(t, spec))

			require.NoError(t, err)
			assert.Contains(t, stderr.String(), "tj: target go: downloading "+strings.Replace(server().URL, "http://", "http://user:xxxxx@", 1)+"/tool\n")
			assert.NotContains(t, stderr.String(), "secret")
		})

		t.Run("an error does not have the password of the address either", func(t *testing.T) {
			RunSetup(t)
			spec := specOf()
			spec.URL = strings.Replace(server().URL, "http://", "http://user:secret@", 1) + "/tool"
			spec.SHA256 = strings.Repeat("0", 64)

			_, err := inRunDirKey(context.Background(), options(), target(t, spec))

			require.Error(t, err)
			assert.ErrorContains(t, err, "xxxxx@")
			assert.NotContains(t, err.Error(), "secret")
		})

		t.Run("a cache of a store and an action cache downloads in the directory it is given", func(t *testing.T) {
			RunSetup(t)
			spec := specOf()
			o := options()
			o.Store = store.NewFiles(filepath.Join(tempDir(), "blobs"))
			o.Actions = actioncache.NewFiles(filepath.Join(tempDir(), "records"))
			o.DownloadsDir = filepath.Join(tempDir(), "mine")
			dir := filepath.Join(o.DownloadsDir, actionOf(t, spec).String()+".d")
			require.NoError(t, os.MkdirAll(dir, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "download"), []byte(body[:1000]), 0o644))

			m, err := inRunDirKey(context.Background(), o, target(t, spec))

			require.NoError(t, err)
			assert.Len(t, m.Entries, 1)
			assert.Equal(t, []string{"bytes=1000-"}, asked(), "what was left there was continued")
		})

		t.Run("each step that fails is an error that names the target", func(t *testing.T) {
			for name, c := range map[string]struct {
				prepare func(t *testing.T, spec *fetchSpec, o *Options)
				want    string
			}{
				"the downloads directory": {func(t *testing.T, _ *fetchSpec, _ *Options) {
					require.NoError(t, os.MkdirAll(filepath.Join(tempDir(), "cache"), 0o755))
					require.NoError(t, os.WriteFile(downloads(), nil, 0o644))
				}, "not a directory"},
				"the look up of the action": {func(t *testing.T, _ *fetchSpec, o *Options) {
					o.Store = store.NewFiles(filepath.Join(tempDir(), "blobs"))
					o.DownloadsDir = downloads()
					o.Actions = brokenActions{actioncache.NewFiles(filepath.Join(tempDir(), "records"))}
				}, "cannot look up its action"},
				"the directory of the download": {func(t *testing.T, spec *fetchSpec, _ *Options) {
					require.NoError(t, os.MkdirAll(downloads(), 0o755))
					require.NoError(t, os.WriteFile(filepath.Join(downloads(), actionOf(t, spec).String()+".d"), nil, 0o644))
				}, "not a directory"},
				"the file of the download": {func(t *testing.T, spec *fetchSpec, _ *Options) {
					require.NoError(t, os.MkdirAll(filepath.Join(downloads(), actionOf(t, spec).String()+".d", "download"), 0o755))
				}, "is a directory"},
				"the store": {func(t *testing.T, _ *fetchSpec, o *Options) {
					o.Store = failingStore{Store: store.NewFiles(filepath.Join(tempDir(), "blobs")), fail: func(key.Key) bool { return true }}
					o.Actions = actioncache.NewFiles(filepath.Join(tempDir(), "records"))
					o.DownloadsDir = downloads()
				}, "cannot add"},
				"the manifest": {func(t *testing.T, _ *fetchSpec, o *Options) {
					o.Store = failingStore{Store: store.NewFiles(filepath.Join(tempDir(), "blobs")), fail: func(k key.Key) bool { return k.Mode == key.Fileset }}
					o.Actions = actioncache.NewFiles(filepath.Join(tempDir(), "records"))
					o.DownloadsDir = downloads()
				}, "cannot keep the manifest"},
				"the record of the action": {func(t *testing.T, _ *fetchSpec, o *Options) {
					o.Store = store.NewFiles(filepath.Join(tempDir(), "blobs"))
					o.Actions = unwritableActions{actioncache.NewFiles(filepath.Join(tempDir(), "records"))}
					o.DownloadsDir = downloads()
				}, "cannot record its action"},
			} {
				t.Run(name, func(t *testing.T) {
					RunSetup(t)
					spec := specOf()
					o := options()
					c.prepare(t, spec, &o)

					_, err := inRunDirKey(context.Background(), o, target(t, spec))

					require.Error(t, err)
					assert.ErrorContains(t, err, c.want)
				})
			}
		})

		t.Run("a context that is done stops the download", func(t *testing.T) {
			RunSetup(t)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			_, err := inRunDirKey(ctx, options(), target(t, specOf()))

			require.Error(t, err)
			assert.ErrorIs(t, err, context.Canceled)
		})
	})
}

// lockedBuffer is a buffer that can be written and read by different goroutines.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
