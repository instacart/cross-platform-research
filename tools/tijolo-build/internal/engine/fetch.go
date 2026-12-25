package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"

	"github.com/instacart/go-merrors/merrors"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/actioncache"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/actionkey"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/download"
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

	// digest is SHA256 as bytes, and action is the key of the action of the fetch:
	// both are made when the target is prepared.
	digest download.Digest
	action actioncache.ActionKey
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
