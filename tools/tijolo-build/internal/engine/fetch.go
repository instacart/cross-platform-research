package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/instacart/go-merrors/merrors"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/actioncache"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/actionkey"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/download"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/store"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/tmputil"
)

// fetchSpec is a target that downloads a file: the bytes of URL, which must have
// the sha256 SHA256, are kept in the store as the file Path. Targets that use it
// (with ":name") get that file. Nothing is copied to tj-out.
type fetchSpec struct {
	Base `yaml:",inline"`
	// URL is where the bytes come from, with the scheme http or https.
	URL string `yaml:"url"`
	// SHA256 is the sha256 of the bytes, in hexadecimal. A download with another
	// digest is an error.
	SHA256 string `yaml:"sha256"`
	// Path is the path of the file for the targets that use this one, relative
	// as the paths of the outputs of an exec target are.
	Path string `yaml:"path"`
	// Executable is whether the file is an executable.
	Executable bool `yaml:"executable"`

	// address is URL as parsed, digest is SHA256 as bytes, and action is the key of
	// the action of the fetch: all three are made when the target is prepared.
	address *url.URL
	digest  download.Digest
	action  actioncache.ActionKey
}

// fetchPathRules are the rules for the path of a fetch target.
var fetchPathRules = pathListRules{field: "path", one: "path", many: "paths"}

// outputs lists the path of the file, which is what lets other targets use it.
func (s *fetchSpec) outputs() []string { return []string{s.Path} }

// prepareFetch checks a fetch target, and reads its digest and makes the key of its
// action.
func prepareFetch(t Target) error {
	spec := t.Spec.(*fetchSpec)
	if spec.URL == "" {
		return merrors.Errorf("%s: target %s is of kind fetch and needs url", configFile, t.Name)
	}
	u, err := url.Parse(spec.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return merrors.Errorf("%s: target %s: url %q must be an http or https address", configFile, t.Name, spec.URL)
	}
	spec.address = u
	if spec.SHA256 == "" {
		return merrors.Errorf("%s: target %s is of kind fetch and needs sha256", configFile, t.Name)
	}
	sum, err := hex.DecodeString(spec.SHA256)
	if err != nil || len(sum) != sha256.Size {
		return merrors.Errorf("%s: target %s: sha256 %q must be %d hexadecimal digits", configFile, t.Name, spec.SHA256, 2*sha256.Size)
	}
	copy(spec.digest[:], sum)
	// The key says what is wrong with a path that is missing, and is made once, here.
	action, err := actionkey.Fetch{SHA256: spec.digest, Path: spec.Path, Executable: spec.Executable}.Key()
	if err != nil {
		return merrors.Wrap(err, merrors.WithMessagef("%s: target %s", configFile, t.Name))
	}
	if err := checkPathList(t, fetchPathRules, []string{spec.Path}); err != nil {
		return err
	}
	spec.action = action
	return nil
}

// downloadPoll is how often a fetch that waits for the lock of its download tries
// again.
const downloadPoll = 100 * time.Millisecond

// runFetch makes the manifest of the file that a fetch target downloads. The
// action of the fetch is answered by the cache when it was fetched before,
// whatever the URL was. Otherwise the bytes are downloaded into a directory named
// after the action, under a lock that makes the tj processes that need the same
// file take turns: the one that comes second finds the file in the cache. A
// download that is cut off stays in that directory, to be continued by the next
// run, and is gone when the file is in the store.
func runFetch(ctx context.Context, o Options, rd *runDir, t Target) (manifest.Manifest, error) {
	spec := t.Spec.(*fetchSpec)
	action := spec.action
	// Looked at first without the lock: a file that is there is not worth waiting
	// for a lock. A failure is not reported here, the look up under the lock does.
	if m, _, hit, err := rd.cache.lookup(action); err == nil && hit {
		rd.restored.Add(1)
		return m, nil
	}
	var m manifest.Manifest
	err := tmputil.WriteNamed(ctx, rd.cache.downloads, action.String(), downloadPoll,
		func() {
			fmt.Fprintf(o.Stderr, "tj: target %s: waiting for another tj to finish downloading the same file\n", t.Name)
		},
		func(io.Writer) error { return nil },
		func(lockFile string) error {
			// Looked up again with the lock held: a tj that had the lock before us
			// has recorded the file by now.
			var hit bool
			var err error
			if m, _, hit, err = rd.cache.lookup(action); err != nil {
				return merrors.Wrap(err, merrors.WithMessagef("target %s: cannot look up its action", t.Name))
			}
			if hit {
				rd.restored.Add(1)
				return nil
			}
			rd.ran.Add(1)
			m, err = fetchFile(ctx, o.Stderr, t.Name, rd.cache, spec, action, stagingOf(lockFile))
			return merrors.Wrap(err, merrors.WithMessagef("target %s", t.Name))
		})
	if err != nil {
		return manifest.Manifest{}, err
	}
	return m, nil
}

// fetchFile downloads the file of spec into the directory dir (which a download
// that was cut off may have started), puts it in the store, records the action, and
// removes dir. The file is an executable when the spec says so, as its mode is part
// of its key.
func fetchFile(ctx context.Context, stderr io.Writer, target string, c *cache, spec *fetchSpec, action actioncache.ActionKey, dir string) (manifest.Manifest, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return manifest.Manifest{}, merrors.Wrap(err)
	}
	// The mode is the one of the file in the store, and a download that a cut off
	// run left has the mode that the same spec gave it.
	mode := os.FileMode(0o644)
	if spec.Executable {
		mode = 0o755
	}
	path := filepath.Join(dir, "download")
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, mode)
	if err != nil {
		return manifest.Manifest{}, merrors.Wrap(err)
	}
	// Said before the download starts, so that a long one is not taken for a hang.
	// The password of the address, if it has one, is not written.
	fmt.Fprintf(stderr, "tj: target %s: downloading %s\n", target, spec.address.Redacted())
	err = download.Get(ctx, http.DefaultClient, spec.address, f, spec.digest)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessagef("cannot download %s", spec.address.Redacted()))
	}
	k, err := store.AddFile(c.store, path)
	if err != nil {
		return manifest.Manifest{}, merrors.Wrap(err)
	}
	m := manifest.Manifest{Entries: map[string]key.Key{spec.Path: k}}
	if _, err := keepManifest(c.store, m); err != nil {
		return manifest.Manifest{}, err
	}
	if err := c.record(action, m); err != nil {
		return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessage("cannot record its action"))
	}
	// The file is in the store: what is left of the download is only in the way, and
	// the cleanup of the downloads directory removes it if this fails.
	_ = os.RemoveAll(dir)
	return m, nil
}
