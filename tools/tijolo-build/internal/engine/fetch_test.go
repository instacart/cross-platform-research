//go:build !notest

package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	. "github.com/instacart/go-testsetup/testsetup"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/actioncache"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/actionkey"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/download"
)

func TestFetch(t *testing.T) {
	sum := sha256.Sum256([]byte("a toolchain"))
	digest := hex.EncodeToString(sum[:])
	specOf := func() *fetchSpec {
		return &fetchSpec{Base: Base{Name: "go", Kind: "fetch"}, URL: "https://example.com/tool", SHA256: digest, Path: "bin/tool"}
	}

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
}
