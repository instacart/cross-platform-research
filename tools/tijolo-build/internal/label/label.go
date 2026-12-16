// Package label parses and prints tijolo labels.
//
// A label is a directory, a target and optional further segments, separated by
// colons: [<dir>]:<target>[:<segment>...]. The directory is the part before the
// first colon; it is empty (the directory of the yml), or ./ followed by a clean
// relative path.
//
// A segment is either a name or a path part. A segment that starts with a slash
// is a path part and contributes to the path of the label; any other segment is
// a name and is dropped when the label is converted to a path. A name cannot
// contain a slash anywhere. So:
//
//	:t                      the target t
//	:t:/file.json           a file, at the path file.json
//	:t:fileset              a fileset named fileset (its name is in no path)
//	:t:fileset:/file.json   file.json inside that fileset (path: file.json)
//	:t:/dir:/file.json      file.json inside the fileset /dir (path: dir/file.json)
//
// The parser does not say what a segment means (a fileset, a subtarget, a file):
// it only classifies each as a name or a path part, and a label has a single
// spelling: anything not in canonical form is rejected, with the form to write
// instead.
package label

import (
	"path"
	"regexp"
	"strings"
	"unicode"

	"github.com/instacart/go-merrors/merrors"
)

// Kind says how a segment contributes to the path of a label.
type Kind int

const (
	// Name is a segment without a leading slash: a name, which is not part of
	// the path.
	Name Kind = iota
	// PathPart is a segment that starts with a slash: it is part of the path.
	PathPart
)

// Segment is one colon-separated piece of a label after the directory.
type Segment struct {
	Kind Kind
	// Text is the segment as written; for a PathPart it starts with a slash.
	Text string
}

// Label is a parsed label.
type Label struct {
	// Dir is "" for the directory of the yml, or ./ followed by a relative path.
	Dir string
	// Segments are the segments after the directory; the first one is the name of
	// the target.
	Segments []Segment
}

// nameRE is what a name may look like: strict to start with.
var nameRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]*$`)

// ValidName reports whether s can be used as a name (of a target or of a
// fileset): letters, digits, - and _, not starting with -.
func ValidName(s string) bool { return nameRE.MatchString(s) }

// Parse reads a label. It rejects anything that is not in canonical form.
func Parse(s string) (Label, error) {
	dir, rest, found := strings.Cut(s, ":")
	if !found {
		if ValidName(s) {
			return Label{}, merrors.Errorf("%q is not a label: a target is written :%s", s, s)
		}
		return Label{}, merrors.Errorf("%q is not a label: it needs a colon, as in :target", s)
	}
	if err := checkDir(dir); err != nil {
		return Label{}, merrors.Wrap(err, merrors.WithMessagef("in label %q", s))
	}
	l := Label{Dir: dir}
	for i, text := range strings.Split(rest, ":") {
		seg, err := parseSegment(i, text)
		if err != nil {
			return Label{}, merrors.Wrap(err, merrors.WithMessagef("in label %q", s))
		}
		l.Segments = append(l.Segments, seg)
	}
	return l, nil
}

// checkDir validates the part before the first colon.
func checkDir(dir string) error {
	if dir == "" {
		return nil
	}
	if err := checkChars(dir); err != nil {
		return merrors.Wrap(err, merrors.WithMessagef("directory %q of the label", dir))
	}
	if canonicalDir(dir) {
		return nil
	}
	// Not canonical: say what to write when there is an obvious spelling, and only
	// when that spelling is itself accepted.
	if fix := "./" + path.Clean(strings.TrimLeft(strings.TrimPrefix(dir, "./"), "/")); !strings.HasPrefix(dir, "/") && canonicalDir(fix) {
		return merrors.Errorf("directory %q of the label must be ./ followed by a clean relative path that stays inside the root: write %s", dir, fix)
	}
	return merrors.Errorf("directory %q of the label must be ./ followed by a clean relative path that stays inside the root", dir)
}

// canonicalDir reports whether a non-empty directory is ./ followed by a clean
// relative path with at least one component that stays inside the root.
func canonicalDir(dir string) bool {
	rel, ok := strings.CutPrefix(dir, "./")
	return ok && rel != "" && rel != "." && !strings.HasPrefix(rel, "/") && path.Clean(rel) == rel && !escapes(rel)
}

// parseSegment classifies and validates the segment number i (0 is the target).
func parseSegment(i int, text string) (Segment, error) {
	switch {
	case text == "":
		return Segment{}, merrors.Errorf("segment %d is empty (empty segments are not supported yet)", i+1)
	case strings.HasPrefix(text, "/"):
		if i == 0 {
			return Segment{}, merrors.Errorf("the target %q must be a name, not a path (names are letters, digits, - and _)", text)
		}
		return parsePathPart(text)
	case strings.Contains(text, "/"):
		// Suggest the path part only for a segment after the target, and only
		// when it would itself be accepted (a target cannot be a path).
		if i > 0 {
			if fix := "/" + path.Clean(text); fix != "/." {
				if _, err := parsePathPart(fix); err == nil {
					return Segment{}, merrors.Errorf("%q is a name and a name cannot contain /: did you mean %s?", text, fix)
				}
			}
		}
		return Segment{}, merrors.Errorf("%q is a name and a name cannot contain /", text)
	case !ValidName(text):
		return Segment{}, merrors.Errorf("%q is not a valid name (letters, digits, - and _, not starting with -)", text)
	}
	return Segment{Kind: Name, Text: text}, nil
}

// parsePathPart validates a segment that starts with a slash.
func parsePathPart(text string) (Segment, error) {
	if err := checkChars(text); err != nil {
		return Segment{}, merrors.Wrap(err, merrors.WithMessagef("path part %q", text))
	}
	rel := text[1:]
	switch {
	case strings.HasPrefix(rel, "/"): // a doubled slash would make Path absolute
		if fix := "/" + path.Clean(strings.TrimLeft(rel, "/")); fix != "/." {
			if _, err := parsePathPart(fix); err == nil {
				return Segment{}, merrors.Errorf("path part %q has an empty component (a doubled slash): write %s", text, fix)
			}
		}
		return Segment{}, merrors.Errorf("path part %q has an empty component (a doubled slash)", text)
	case path.Clean(rel) == ".": // "", ".", "./." or "a/..": the directory itself
		return Segment{}, merrors.Errorf("path part %q needs at least one component", text)
	case escapes(path.Clean(rel)): // also catches a .. that only shows up after cleaning
		return Segment{}, merrors.Errorf("path part %q leaves the root (.. is not supported)", text)
	case path.Clean(rel) != rel:
		return Segment{}, merrors.Errorf("path part %q is not normalized: write /%s", text, path.Clean(rel))
	}
	return Segment{Kind: PathPart, Text: text}, nil
}

// escapes reports whether the relative path leaves its root.
func escapes(rel string) bool { return rel == ".." || strings.HasPrefix(rel, "../") }

// checkChars rejects control characters and backslashes, which a path in a label
// never has (slashes are forward).
func checkChars(s string) error {
	for _, r := range s {
		if unicode.IsControl(r) {
			return merrors.Errorf("it has a control character (%U)", r)
		}
		if r == '\\' {
			return merrors.Errorf("it has a backslash (paths use forward slashes)")
		}
	}
	return nil
}

// String prints the label in its canonical form, the one Parse accepts.
func (l Label) String() string {
	parts := make([]string, len(l.Segments))
	for i, s := range l.Segments {
		parts[i] = s.Text
	}
	return l.Dir + ":" + strings.Join(parts, ":")
}

// Target is the name of the target: the first segment, or "" for a Label that Parse did not make.
func (l Label) Target() string {
	if len(l.Segments) == 0 {
		return ""
	}
	return l.Segments[0].Text
}

// Path converts the label to a path, relative to Dir and with forward slashes:
// the path parts, joined, without the leading slash. Names are dropped. It is
// "" when the label has no path part.
func (l Label) Path() string {
	var b strings.Builder
	for _, s := range l.Segments {
		if s.Kind == PathPart {
			b.WriteString(s.Text)
		}
	}
	return strings.TrimPrefix(b.String(), "/")
}
