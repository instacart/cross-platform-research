package engine

import (
	"context"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/instacart/go-merrors/merrors"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
)

// filesetSpec is a target that only names files of the project: the files of
// the paths and patterns in Include. Targets that use it (with ":name") get
// exactly those files, so a set of sources is written once.
type filesetSpec struct {
	Base `yaml:",inline"`
	// Include are files and directories of the project, relative to the
	// project directory, as in the inputs of an exec target, and patterns of
	// files (see isPattern).
	Include []string `yaml:"include"`
}

// patternChars are the characters that make an include entry a pattern: *, ?,
// [ and { as in doublestar (a backslash is not allowed in a path anyway).
const patternChars = "*?[{"

// isPattern is whether an include entry is a pattern of files, and not a path.
// A pattern is written as in doublestar: * and ? stay in one name, [abc] is a
// set, {a,b} is a choice, and ** as a whole name is any number of directories.
func isPattern(entry string) bool { return strings.ContainsAny(entry, patternChars) }

// includeRules are the rules for the include list: paths of the project.
var includeRules = pathListRules{field: "include", one: "include entry", many: "include entries"}

// outputs lists the paths the target names, which is what lets other targets use
// it.
func (s *filesetSpec) outputs() []string { return s.Include }

// checkFileset checks a fileset target.
func checkFileset(t Target) error {
	spec := t.Spec.(*filesetSpec)
	if len(spec.Include) == 0 {
		return merrors.Errorf("%s: target %s is of kind fileset and needs include", configFile, t.Name)
	}
	if err := checkPathList(t, includeRules, spec.Include); err != nil {
		return err
	}
	for _, entry := range spec.Include {
		if isPattern(entry) && !doublestar.ValidatePattern(entry) {
			return merrors.Errorf("%s: target %s: include entry %q is not a valid pattern", configFile, t.Name, entry)
		}
	}
	return nil
}

// expandInclude turns the include entries into paths. A path stays as it is,
// and a pattern becomes the files of the project it matches, each once even
// when two patterns match it. The files under tj-out, and the files in a
// directory named .git at any depth, are never matched. A pattern that matches no file is an error, as a path that does not
// exist is.
func expandInclude(projectDir string, include []string) ([]string, error) {
	var paths []string
	given := map[string]bool{}
	matched := map[string]bool{}
	for _, entry := range include {
		if !isPattern(entry) {
			paths = append(paths, entry)
			given[entry] = true
			continue
		}
		found := false
		err := doublestar.GlobWalk(os.DirFS(projectDir), entry, func(path string, _ fs.DirEntry) error {
			if underDir(path, outDir) || slices.Contains(strings.Split(path, "/"), ".git") {
				return nil
			}
			found = true
			matched[path] = true
			return nil
		}, doublestar.WithFilesOnly(), doublestar.WithNoFollow())
		if err != nil {
			return nil, merrors.Wrap(err, merrors.WithMessagef("include entry %q", entry))
		}
		if !found {
			return nil, merrors.Errorf("include entry %q matches no file of the project", entry)
		}
	}
	for _, path := range slices.Sorted(maps.Keys(matched)) {
		if !given[path] {
			paths = append(paths, path)
		}
	}
	return paths, nil
}

// underDir is whether path is dir or is inside it.
func underDir(path, dir string) bool { return path == dir || strings.HasPrefix(path, dir+"/") }

// runFileset makes the manifest of the files a fileset target names. Nothing is
// run and nothing is copied to tj-out: the files are in the store, and the
// targets that use the fileset get them from there.
func runFileset(_ context.Context, o Options, rd *runDir, t Target) (manifest.Manifest, error) {
	spec := t.Spec.(*filesetSpec)
	paths, err := expandInclude(o.Dir, spec.Include)
	if err != nil {
		return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessagef("target %s: cannot collect its files", t.Name))
	}
	m, _, err := addInputs(rd.cache.store, o.Dir, paths, rd.made)
	if err != nil {
		return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessagef("target %s: cannot collect its files", t.Name))
	}
	return m, nil
}
