// Package fileselect picks files of a directory tree by paths and patterns, as
// Bazel's glob does: a list to include and a list to exclude. It walks the tree
// once and enters only the directories where an entry can still match, so a
// pattern with a fixed start (internal/store/**/*.go) reads only that directory.
package fileselect

import (
	"errors"
	"io/fs"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/instacart/go-merrors/merrors"
)

// Entry is one path or pattern, split into its names. A name is matched on its
// own with doublestar's rules (* and ? stay in one name, [abc] is a set, {a,b} is
// a choice), except that a name that is exactly ** matches any number of
// directories, none included.
type Entry struct {
	text  string
	names []string
	// plain is whether no name is a pattern (none has a *, ?, [, { or \, which
	// escapes): the entry names one path.
	plain bool
}

// String is the entry as it was written.
func (e Entry) String() string { return e.text }

// Parse reads an entry: a path of the tree with forward slashes, written without
// . or .., whose names may be patterns. The message of an error finishes the
// sentence "the entry ... " ("is not a valid pattern").
func Parse(text string) (Entry, error) {
	if text == "." || !fs.ValidPath(text) {
		return Entry{}, merrors.Errorf("is not a relative path of the tree")
	}
	if group := groupWithSlash(text); group != "" {
		return Entry{}, merrors.Errorf("has a / inside %s, which is not supported", group)
	}
	names := strings.Split(text, "/")
	for _, name := range names {
		if !doublestar.ValidatePattern(name) {
			return Entry{}, merrors.Errorf("is not a valid pattern")
		}
	}
	return Entry{text: text, names: names, plain: !hasPattern(text)}, nil
}

// MustParse is Parse for an entry that is known to be valid, such as one written
// in the code: it panics when it is not.
func MustParse(text string) Entry {
	e, err := Parse(text)
	if err != nil {
		panic(merrors.Wrap(err, merrors.WithMessagef("fileselect: entry %q", text)))
	}
	return e
}

// hasPattern says whether a name has a character that doublestar reads as part
// of a pattern (\ escapes the next one), so that it may match more than itself.
func hasPattern(name string) bool { return strings.ContainsAny(name, `*?[{\`) }

// groupWithSlash says which group, {} or [], has a / inside it (and so would split
// in two names that are not patterns by themselves), or "" when none does. A
// backslash escapes the next character. Choices nest ({a,{b,c}}), so {} is counted;
// a set does not (a [ inside one is itself, and the first ] ends it), so [] is a flag.
func groupWithSlash(text string) string {
	braces, bracket := 0, false
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\\':
			i++
		case '[':
			bracket = true
		case ']':
			bracket = false
		case '{':
			if !bracket {
				braces++
			}
		case '}':
			if !bracket && braces > 0 {
				braces--
			}
		case '/':
			if bracket {
				return "[]"
			}
			if braces > 0 {
				return "{}"
			}
		}
	}
	return ""
}

// NotFoundError is the error of an include entry with no pattern in it whose
// path is not in the tree.
type NotFoundError struct {
	merrors.BaseError
	Entry string
}

// Select returns the files of fsys, sorted, that include names and exclude does
// not. An entry that matches a directory names everything in it. An include entry
// with no pattern in it must be in the tree (a NotFoundError for the first one, in
// the order given, that is not, or an error when its path goes through a symlink);
// a pattern that matches nothing is fine. A path that exclude leaves out is not
// looked for, as long as the walk gets to the directory that exclude cuts: with a
// parent that is not in the tree, the entry is still not found.
//
// A directory is read only when an entry may match more than one name in it: when
// every entry that is still alive in a directory waits for a name with no
// pattern, those names are looked up one by one, so that a path like
// cmd/tj/main.go reads nothing. In a directory that is read, a name with no
// pattern that the listing lacks is looked up as well.
//
// A name that is looked up when nothing is read is matched as the file system
// matches it: on one that ignores case (macOS, Windows), CMD/main.go finds
// cmd/main.go and is returned as it was written. When the directory is read, the
// names are the ones on disk, and a name that the listing lacks and the file
// system finds anyway is an error that says how the disk spells it.
//
// A symlink is never entered. One that an entry matches is a file of the result,
// and it is for the caller to say what it thinks of it. For that fsys must say
// what is a symlink, which is an fs.ReadLinkFS (os.DirFS and fstest.MapFS are
// one): Select is an error for any other, as fs.Lstat would follow the links.
func Select(fsys fs.FS, include, exclude []Entry) ([]string, error) {
	if _, ok := fsys.(fs.ReadLinkFS); !ok {
		return nil, merrors.Errorf("the file system cannot tell a symlink: it is not an fs.ReadLinkFS")
	}
	in, ex := start(include), start(exclude)
	if ex.matched() {
		// An exclude entry matches the root itself (it is **): nothing is left.
		return nil, nil
	}
	if !in.matched() && len(in.set) == 0 {
		return nil, nil
	}
	w := &walker{fsys: fsys, found: map[*Entry]bool{}}
	if err := w.walk(".", in, ex, in.matched()); err != nil {
		return nil, err
	}
	for i := range include {
		if include[i].plain && !w.found[&include[i]] {
			return nil, missing(fsys, &include[i])
		}
	}
	slices.Sort(w.files)
	return w.files, nil
}

// missing is the error of an include entry with no pattern in it that the walk did
// not find: where its path stops, which is a symlink when it goes through one (the
// walk never enters one, so the path looks as if it were not there).
func missing(fsys fs.FS, e *Entry) error {
	for i := 0; i < len(e.names)-1; i++ {
		path := strings.Join(e.names[:i+1], "/")
		if info, err := fs.Lstat(fsys, path); err == nil && info.Mode()&fs.ModeSymlink != 0 {
			return merrors.Errorf("%s is a symlink (symlinks are not supported yet)", path)
		}
	}
	return &NotFoundError{
		BaseError: merrors.NewBaseError(merrors.WithMessagef("%s does not exist", e.text)),
		Entry:     e.text,
	}
}

// A candidate is an entry that may still match something in the directory being
// read, and how many of its names the path walked so far has matched: at is the
// index of the name it waits for.
type candidate struct {
	entry *Entry
	at    int
}

// candidates are the candidates of a directory, and the entries that have matched
// the path of the directory itself (all their names). Such an entry is not kept in
// the set: it has nothing left to match.
type candidates struct {
	set  map[candidate]bool
	done []*Entry
	// literal has the names with no pattern that candidates wait for.
	literal map[string]bool
	// pattern says that a candidate waits for a name that has a pattern, so that
	// any name of the directory may match it: the directory has to be read.
	pattern bool
}

// matched says whether an entry has matched the path of the directory.
func (cs candidates) matched() bool { return len(cs.done) > 0 }

// add puts c in the set. When c waits for a **, the candidate that goes past it
// is added too, since ** may stand for no directory at all.
func (cs *candidates) add(c candidate) {
	for {
		if c.at == len(c.entry.names) {
			cs.done = append(cs.done, c.entry)
			return
		}
		if cs.set[c] {
			// It is there already, and so is what follows it.
			return
		}
		if cs.set == nil {
			cs.set = map[candidate]bool{}
		}
		cs.set[c] = true
		cs.note(c)
		if c.entry.names[c.at] != "**" {
			return
		}
		c.at++
	}
}

// note records the name that the candidate c waits for.
func (cs *candidates) note(c candidate) {
	name := c.entry.names[c.at]
	if hasPattern(name) {
		cs.pattern = true
		return
	}
	if cs.literal == nil {
		cs.literal = map[string]bool{}
	}
	cs.literal[name] = true
}

// start is the candidates at the root of the tree: every entry, with no name
// matched yet.
func start(entries []Entry) candidates {
	var cs candidates
	for i := range entries {
		cs.add(candidate{entry: &entries[i]})
	}
	return cs
}

// advance is the candidates after the walk goes into the file or directory called
// name: those whose next name matches it move one name on, and a ** stays where
// it is, since it stands for this name too.
func (cs candidates) advance(name string) candidates {
	var next candidates
	for c := range cs.set {
		if c.entry.names[c.at] == "**" {
			next.add(c)
			continue
		}
		// The names were checked when the entry was parsed.
		if ok, _ := doublestar.Match(c.entry.names[c.at], name); ok {
			c.at++
			next.add(c)
		}
	}
	return next
}

type walker struct {
	fsys  fs.FS
	files []string
	// found are the include entries with no pattern in them that the walk reached.
	found map[*Entry]bool
}

// walk goes through the directory dir ("." for the root). include and exclude are
// the candidates that may match below it. all says that an include entry matched
// dir or a directory above it, so that every file below is selected unless
// exclude leaves it out.
func (w *walker) walk(dir string, include, exclude candidates, all bool) error {
	children, err := w.children(dir, include, all)
	if err != nil {
		return err
	}
	for _, e := range children {
		path := join(dir, e.Name())
		ex := exclude.advance(e.Name())
		in := include.advance(e.Name())
		w.reach(in, ex.matched())
		if ex.matched() {
			continue
		}
		selected := all || in.matched()
		if !e.IsDir() {
			// A symlink is here too: it is not entered.
			if selected {
				w.files = append(w.files, path)
			}
			continue
		}
		if selected || len(in.set) > 0 {
			if err := w.walk(path, in, ex, selected); err != nil {
				return err
			}
		}
	}
	return nil
}

// reach records the include entries with no pattern in them that the walk has
// reached: those that matched the path, and, when exclude leaves the path out
// (with all that is below it), those that were going below it.
func (w *walker) reach(in candidates, excluded bool) {
	for _, entry := range in.done {
		w.found[entry] = true
	}
	if excluded {
		for c := range in.set {
			w.found[c.entry] = true
		}
	}
}

// children are the files and directories of dir to look at. The directory is read,
// unless nothing is selected in all of it and every entry still alive waits for a
// name with no pattern: then those names are looked up, which is what a path like
// cmd/tj/main.go needs. A name with no pattern that a directory that is read does
// not list is looked up too. One that is found is an error: usually a file system
// that ignores case, and then the error says how the disk spells it, but it can be
// a file that was made after the listing.
func (w *walker) children(dir string, include candidates, all bool) ([]fs.DirEntry, error) {
	var children []fs.DirEntry
	read := include.pattern || all
	if read {
		var err error
		if children, err = fs.ReadDir(w.fsys, dir); err != nil {
			return nil, merrors.Wrap(err)
		}
	}
	listed := children
	have := map[string]bool{}
	if len(include.literal) > 0 {
		for _, c := range listed {
			have[c.Name()] = true
		}
	}
	// unlisted are the names found that a directory that was read does not list.
	var unlisted []string
	for name := range include.literal {
		if have[name] {
			continue
		}
		info, err := fs.Lstat(w.fsys, join(dir, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, merrors.Wrap(err)
		}
		children = append(children, fs.FileInfoToDirEntry(info))
		if read {
			unlisted = append(unlisted, name)
		}
	}
	if len(unlisted) > 0 {
		// A name that the listing lacks and that was found. On a file system that
		// ignores case that is a name spelled in another case. It can also be a
		// file made after the listing, or another spelling of the name (Unicode
		// normalization, a short name), which EqualFold does not see. The lookups
		// ran in any order: the error is the one of the first name as it was asked.
		name := slices.Min(unlisted)
		for _, c := range listed {
			if strings.EqualFold(c.Name(), name) {
				return nil, merrors.Errorf("%s is spelled %s on disk: this file system ignores case, so write the path as the disk has it, or rename the path on the disk", join(dir, name), join(dir, c.Name()))
			}
		}
		return nil, merrors.Errorf("%s is found by the file system but is not in the listing of %s: the disk may spell it differently, or the file may be new", join(dir, name), dir)
	}
	return children, nil
}

// join is the path of the name in dir ("." is the root).
func join(dir, name string) string {
	if dir == "." {
		return name
	}
	return dir + "/" + name
}
