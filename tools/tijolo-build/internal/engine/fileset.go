package engine

import (
	"context"
	"errors"
	"os"

	"github.com/instacart/go-merrors/merrors"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/fileselect"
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
	// Exclude are paths and patterns of the files to leave out of what Include
	// names. A path or pattern that matches a directory leaves out everything in
	// it.
	Exclude []string `yaml:"exclude"`

	// include and exclude are the same lists, parsed when the target is prepared
	// (exclude has the entries of defaultExclude at its end).
	include, exclude []fileselect.Entry
}

// includeRules are the rules for the include list: paths of the project.
var includeRules = pathListRules{field: "include", one: "include entry", many: "include entries"}

// excludeRules are the rules for the exclude list: paths and patterns of the
// project. An entry under tj-out takes nothing that was not taken already, so
// it is not an error.
var excludeRules = pathListRules{field: "exclude", one: "exclude entry", many: "exclude entries", underOutDir: true}

// outputs lists the paths the target names, which is what lets other targets use
// it.
func (s *filesetSpec) outputs() []string { return s.Include }

// prepareFileset checks a fileset target, and reads its lists of paths and
// patterns.
func prepareFileset(t Target) error {
	spec := t.Spec.(*filesetSpec)
	if len(spec.Include) == 0 {
		return merrors.Errorf("%s: target %s is of kind fileset and needs include", configFile, t.Name)
	}
	if err := checkPathList(t, includeRules, spec.Include); err != nil {
		return err
	}
	if err := checkPathList(t, excludeRules, spec.Exclude); err != nil {
		return err
	}
	var err error
	if spec.include, err = parseEntries(t, includeRules, spec.Include); err != nil {
		return err
	}
	if spec.exclude, err = parseEntries(t, excludeRules, spec.Exclude); err != nil {
		return err
	}
	spec.exclude = append(spec.exclude, defaultExclude...)
	return nil
}

// defaultExclude is what no fileset takes, whatever its lists say: the files of a
// directory named .git (a submodule or a worktree has its own, at any depth) and
// of one named like the output directory (a project below this one has its own).
var defaultExclude = []fileselect.Entry{fileselect.MustParse("**/.git"), fileselect.MustParse("**/" + outDir)}

// parseEntries reads the entries of a list as paths and patterns.
func parseEntries(t Target, rules pathListRules, list []string) ([]fileselect.Entry, error) {
	var entries []fileselect.Entry
	for _, text := range list {
		entry, err := fileselect.Parse(text)
		if err != nil {
			return nil, merrors.Errorf("%s: target %s: %s entry %q %s", configFile, t.Name, rules.field, text, err.Error())
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// runFileset makes the manifest of the files a fileset target names. Nothing is
// run and nothing is copied to tj-out: the files are in the store, and the
// targets that use the fileset get them from there.
func runFileset(_ context.Context, o Options, rd *runDir, t Target) (manifest.Manifest, error) {
	spec := t.Spec.(*filesetSpec)
	if len(spec.include) == 0 {
		// prepareFileset reads the lists, and needs at least one include entry.
		return manifest.Manifest{}, merrors.Errorf("target %s: the fileset was not prepared", t.Name)
	}
	files, err := fileselect.Select(os.DirFS(o.Dir), spec.include, spec.exclude)
	var notFound *fileselect.NotFoundError
	if errors.As(err, &notFound) {
		err = merrors.Wrap(err, merrors.WithMessagef("include entry %s does not exist in the project", notFound.Entry), merrors.OmitWrappedMessage())
	}
	if err != nil {
		return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessagef("target %s: cannot collect its files", t.Name))
	}
	m, _, err := collect(rd.cache.store, o.Dir, "include entry", files, rd.made)
	if err != nil {
		return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessagef("target %s: cannot collect its files", t.Name))
	}
	return m, nil
}
