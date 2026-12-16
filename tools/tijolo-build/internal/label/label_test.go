//go:build !notest

package label

import (
	"path"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLabel(t *testing.T) {
	t.Run("ValidName", func(t *testing.T) {
		for _, name := range []string{"a", "A1", "_x", "a-b_c", "0", "build-2"} {
			assert.True(t, ValidName(name), name)
		}
		for _, name := range []string{"", "-a", "a b", "a/b", "a:b", "a.b", "é"} {
			assert.False(t, ValidName(name), "%q", name)
		}
	})

	t.Run("Parse accepts the labels of the design", func(t *testing.T) {
		for _, c := range []struct {
			in       string
			dir      string
			segments []Segment
			path     string
		}{
			{":t", "", []Segment{{Name, "t"}}, ""},
			{":t:/file.json", "", []Segment{{Name, "t"}, {PathPart, "/file.json"}}, "file.json"},
			{":t:/dir", "", []Segment{{Name, "t"}, {PathPart, "/dir"}}, "dir"},
			{":t:/dir/file.json", "", []Segment{{Name, "t"}, {PathPart, "/dir/file.json"}}, "dir/file.json"},
			{":t:fileset", "", []Segment{{Name, "t"}, {Name, "fileset"}}, ""},
			{":t:fileset:/file.json", "", []Segment{{Name, "t"}, {Name, "fileset"}, {PathPart, "/file.json"}}, "file.json"},
			{":t:/dir:/file.json", "", []Segment{{Name, "t"}, {PathPart, "/dir"}, {PathPart, "/file.json"}}, "dir/file.json"},
			{"./sub:t", "./sub", []Segment{{Name, "t"}}, ""},
			{"./a/b:t:/x/y.z", "./a/b", []Segment{{Name, "t"}, {PathPart, "/x/y.z"}}, "x/y.z"},
			{":a-b_1:f-1:/x", "", []Segment{{Name, "a-b_1"}, {Name, "f-1"}, {PathPart, "/x"}}, "x"},
		} {
			t.Run(c.in, func(t *testing.T) {
				l, err := Parse(c.in)

				require.NoError(t, err)
				assert.Equal(t, c.dir, l.Dir)
				assert.Equal(t, c.segments, l.Segments)
				assert.Equal(t, c.path, l.Path())
				assert.Equal(t, c.in, l.String(), "a label prints as it was written")
				assert.Equal(t, c.segments[0].Text, l.Target())
			})
		}
	})

	t.Run("Parse rejects what is not in canonical form, and says what to write", func(t *testing.T) {
		for _, c := range []struct{ in, want string }{
			// no colon, or a bare name
			{"t", "a target is written :t"},
			{"a/b", "it needs a colon"},
			{"", "it needs a colon"},
			// the directory
			{"sub:t", "write ./sub"},
			{"sub/x:t", "write ./sub/x"},
			{"./a/:t", "write ./a"},
			{"./a//b:t", "write ./a/b"},
			{".//a:t", "write ./a"},
			{"./a/../b:t", "write ./b"},
			{"./:t", "must be ./ followed by a clean relative path"},
			{".:t", "must be ./ followed by a clean relative path"},
			{"/abs:t", "must be ./ followed by a clean relative path"},
			{"../x:t", "must be ./ followed by a clean relative path"},
			{"./..:t", "must be ./ followed by a clean relative path"},
			{"./../x:t", "must be ./ followed by a clean relative path"},
			{"./.:t", "must be ./ followed by a clean relative path"},
			{"./a\\b:t", "backslash"},
			{"./a\x01:t", "control character"},
			// empty segments
			{":", "segment 1 is empty"},
			{":t:", "segment 2 is empty"},
			{"::t", "segment 1 is empty"},
			{":t::x", "segment 2 is empty"},
			// names
			{":-t", `"-t" is not a valid name`},
			{":t:a b", `"a b" is not a valid name`},
			{":t:a.b", `"a.b" is not a valid name`},
			{":t:a/b", `a name cannot contain /: did you mean /a/b?`},
			{":t:a/", `a name cannot contain /: did you mean /a?`},
			{":t:a/./b", `a name cannot contain /: did you mean /a/b?`},
			{":t:a/../b", `a name cannot contain /: did you mean /b?`},
			{":a/b", `a name cannot contain /`},
			{":/t", "the target"},
			// path parts
			{":t://a", "has an empty component (a doubled slash): write /a"},
			{":t://a//b", "has an empty component (a doubled slash): write /a/b"},
			{":t://", "has an empty component (a doubled slash)"},
			{":t://..", "has an empty component (a doubled slash)"},
			{":t:/dir://x", "has an empty component (a doubled slash): write /x"},
			{":t:/", "needs at least one component"},
			{":t:/.", "needs at least one component"},
			{":t:/./.", "needs at least one component"},
			{":t:/a/..", "needs at least one component"},
			{":t:/dir:/.", "needs at least one component"},
			{":t:/a/", "is not normalized: write /a"},
			{":t:/a//b", "is not normalized: write /a/b"},
			{":t:/./a", "is not normalized: write /a"},
			{":t:/a/../b", "is not normalized: write /b"},
			{":t:/..", "leaves the root"},
			{":t:/a/../..", "leaves the root"},
			{":t:/a/../../x", "leaves the root"},
			{":t:/../x", "leaves the root"},
			{":t:/a\\b", "backslash"},
			{":t:/a\tb", "control character"},
		} {
			t.Run(c.in, func(t *testing.T) {
				_, err := Parse(c.in)

				require.Error(t, err)
				assert.Contains(t, err.Error(), c.want)
			})
		}
	})

	t.Run("no hint when the suggested path would be rejected too", func(t *testing.T) {
		for _, in := range []string{":t:../x", ":t:./", ":a/b", ":t://", ":t://.."} {
			_, err := Parse(in)

			require.Error(t, err, in)
			assert.NotContains(t, err.Error(), "did you mean", in)
		}
	})

	t.Run("every error names the whole label", func(t *testing.T) {
		for _, in := range []string{":t:a/b", "sub:t", "./..:t", ":t:/a/"} {
			_, err := Parse(in)

			require.Error(t, err, in)
			assert.Contains(t, err.Error(), `in label "`+in+`"`, in)
		}
	})

	t.Run("every string over a small alphabet either fails or has a single canonical spelling", func(t *testing.T) {
		// All the strings of up to 6 characters made of : / . a -. Whatever Parse
		// accepts must print as it was written, have a relative clean path and have
		// names and path parts of the right shape.
		alphabet := []byte{':', '/', '.', 'a', '-'}
		accepted, hints := 0, 0
		hintRE := regexp.MustCompile(`(?:write|did you mean) ([^\s:?]+)`)
		var walk func(prefix []byte, left int)
		walk = func(prefix []byte, left int) {
			s := string(prefix)
			if l, err := Parse(s); err == nil {
				accepted++
				assert.Equal(t, s, l.String(), "%q must print as written", s)
				p := l.Path()
				assert.False(t, strings.HasPrefix(p, "/"), "%q has an absolute path %q", s, p)
				assert.True(t, p == "" || path.Clean(p) == p, "%q has a path %q that is not clean", s, p)
				assert.False(t, strings.HasPrefix(p, "../") || p == "..", "%q has a path %q outside the root", s, p)
				assert.True(t, l.Dir == "" || strings.HasPrefix(l.Dir, "./"), "%q has the directory %q", s, l.Dir)
				for _, seg := range l.Segments {
					if seg.Kind == Name {
						assert.True(t, ValidName(seg.Text), "%q has the name %q", s, seg.Text)
					} else {
						assert.True(t, strings.HasPrefix(seg.Text, "/") && len(seg.Text) > 1, "%q has the path part %q", s, seg.Text)
					}
				}
			} else if m := hintRE.FindStringSubmatch(err.Error()); m != nil {
				// The spelling an error suggests must itself be accepted.
				hints++
				if strings.HasPrefix(m[1], "./") {
					assert.True(t, canonicalDir(m[1]), "%q suggests the directory %q, which is not accepted", s, m[1])
				} else {
					_, err := parsePathPart(m[1])
					assert.NoError(t, err, "%q suggests the path part %q, which is not accepted", s, m[1])
				}
			}
			if left == 0 {
				return
			}
			for _, c := range alphabet {
				walk(append(prefix[:len(prefix):len(prefix)], c), left-1)
			}
		}
		walk(nil, 6)

		assert.Greater(t, accepted, 50, "the enumeration should reach many valid labels")
		assert.Greater(t, hints, 50, "the enumeration should reach many suggestions")
	})

	t.Run("Target and Path of a Label that Parse did not make", func(t *testing.T) {
		var l Label

		assert.Equal(t, "", l.Target())
		assert.Equal(t, "", l.Path())
		assert.Equal(t, ":", l.String())
	})
}
