//go:build !notest

package casetest

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/instacart/go-merrors/merrors"
	"github.com/instacart/go-testhooks/testhooks"
	"go.yaml.in/yaml/v3"
)

// readCaseErrHook lets a test make reading case.yml fail.
var readCaseErrHook = testhooks.NewErrHook()

// Case is the content of a case's case.yml: how the engine is run and what
// the run must produce.
type Case struct {
	// Args are the command line arguments given to the engine.
	Args []string `yaml:"args"`
	// ExitCode is the exit code the engine must return. When it is not set
	// the engine must succeed (exit code 0).
	ExitCode *int `yaml:"exit_code"`
	// OutputsMatching lists paths (relative to the project directory, with
	// forward slashes). Each must exist after the run and have the same
	// content as the file with the same path under the case's output/
	// directory.
	OutputsMatching []string `yaml:"outputs_matching"`
	// Ignore lists paths (files, or directories with everything under them)
	// that the run may create without them being checked. Any other file the
	// run creates, that is neither an input nor listed in OutputsMatching, is
	// an error.
	Ignore []string `yaml:"ignore"`
}

// loadCase reads and checks caseDir/case.yml. Unknown fields are an error,
// so a misspelled field cannot silently check nothing.
func loadCase(caseDir string) (Case, error) {
	data, err := os.ReadFile(filepath.Join(caseDir, "case.yml"))
	err = readCaseErrHook.Apply(err)
	if errors.Is(err, fs.ErrNotExist) {
		return Case{}, merrors.Errorf("case %s has no case.yml", caseDir)
	}
	if err != nil {
		return Case{}, merrors.Wrap(err)
	}
	var c Case
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); errors.Is(err, io.EOF) {
		return Case{}, merrors.Errorf("%s/case.yml is empty", caseDir)
	} else if err != nil {
		return Case{}, merrors.Wrap(err, merrors.WithMessagef("cannot read %s/case.yml", caseDir))
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return Case{}, merrors.Errorf("%s/case.yml must hold a single YAML document", caseDir)
	}
	if len(c.OutputsMatching) == 0 && c.ExitCode == nil {
		return Case{}, merrors.Errorf("%s/case.yml expects nothing: set outputs_matching or exit_code", caseDir)
	}
	if c.ExitCode != nil && (*c.ExitCode < 0 || *c.ExitCode > 255) {
		return Case{}, merrors.Errorf("%s/case.yml: exit_code %d must be between 0 and 255", caseDir, *c.ExitCode)
	}
	seen := map[string]bool{}
	for _, p := range c.OutputsMatching {
		if err := checkPath(p); err != nil {
			return Case{}, merrors.Wrap(err, merrors.WithMessagef("%s/case.yml: outputs_matching", caseDir))
		}
		if seen[p] {
			return Case{}, merrors.Errorf("%s/case.yml: outputs_matching lists %s twice", caseDir, p)
		}
		seen[p] = true
	}
	seenIgnore := map[string]bool{}
	for _, p := range c.Ignore {
		if err := checkPath(p); err != nil {
			return Case{}, merrors.Wrap(err, merrors.WithMessagef("%s/case.yml: ignore", caseDir))
		}
		if seenIgnore[p] {
			return Case{}, merrors.Errorf("%s/case.yml: ignore lists %s twice", caseDir, p)
		}
		seenIgnore[p] = true
		for _, q := range c.OutputsMatching {
			if ignored(q, []string{p}) {
				return Case{}, merrors.Errorf("%s/case.yml: ignore %s covers %s, which outputs_matching lists and checks", caseDir, p, q)
			}
		}
	}
	return c, nil
}

// checkPath requires a clean, relative path written with forward slashes.
func checkPath(p string) error {
	switch {
	case p == "":
		return merrors.New("empty path")
	case strings.Contains(p, `\`):
		return merrors.Errorf("path %q must use forward slashes", p)
	case path.IsAbs(p):
		return merrors.Errorf("path %q must be relative", p)
	case path.Clean(p) != p || p == "." || p == ".." || strings.HasPrefix(p, "../"):
		return merrors.Errorf("path %q must be clean and stay inside the project", p)
	}
	return nil
}
