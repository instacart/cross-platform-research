package engine

import (
	"context"

	"github.com/instacart/go-merrors/merrors"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
)

// filesetSpec is a target that only names files of the project: the files of
// the paths in Include. Targets that use it (with ":name") get exactly those
// files, so a set of sources is written once.
type filesetSpec struct {
	Base `yaml:",inline"`
	// Include are files and directories of the project, relative to the
	// project directory, as in the inputs of an exec target.
	Include []string `yaml:"include"`
}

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
	return nil
}

// runFileset makes the manifest of the files a fileset target names. Nothing is
// run and nothing is copied to tj-out: the files are in the store, and the
// targets that use the fileset get them from there.
func runFileset(_ context.Context, o Options, rd *runDir, t Target) (manifest.Manifest, error) {
	spec := t.Spec.(*filesetSpec)
	m, _, err := addInputs(rd.cache.store, o.Dir, spec.Include, rd.made)
	if err != nil {
		return manifest.Manifest{}, merrors.Wrap(err, merrors.WithMessagef("target %s: cannot collect its files", t.Name))
	}
	return m, nil
}
