package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/instacart/go-merrors/merrors"
	"github.com/instacart/go-testhooks/testhooks"
	"go.yaml.in/yaml/v3"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/label"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/manifest"
)

// configFile is the name of the file that describes the project's targets.
const configFile = "tijolo-build.yml"

// Config is the content of a tijolo-build.yml.
type Config struct {
	// Targets are the targets in the order they run in: the order of the
	// file, except that a target is preceded by the targets whose outputs it
	// uses (see orderTargets).
	Targets []Target
}

// Base holds the fields every target has, whatever its kind. Each kind's
// spec embeds it, so a field that is not a field of the kind is not allowed.
type Base struct {
	Name string `yaml:"name"`
	// Kind says how the target is built, see kinds.
	Kind string `yaml:"kind"`
}

// Spec is a target as written in the file: a pointer to the struct of its
// kind, which embeds Base and adds the fields of that kind. It also says
// what the target takes from other targets and what it produces, which is what
// orders the targets: Base gives a kind that has neither the empty answers, and
// a kind that has them defines the methods on its own struct.
type Spec interface {
	base() Base
	// uses lists the targets whose outputs the target takes.
	uses() []string
	// outputs lists the paths the target produces.
	outputs() []string
}

func (b Base) base() Base { return b }

func (Base) uses() []string    { return nil }
func (Base) outputs() []string { return nil }

// execSpec is a target of kind exec.
type execSpec struct {
	Base `yaml:",inline"`
	// Command is the shell command.
	Command string `yaml:"command"`
	// Inputs are what the command needs, copied into the directory it runs
	// in (and nothing else is): files and directories of the project,
	// relative to the project directory, and :target, all the outputs of
	// another target, which land at their own relative paths.
	Inputs []string `yaml:"inputs"`
	// Outputs are the files and directories the command must create,
	// relative to the directory it runs in. They are copied out to
	// tj-out/<target>/ in the project directory.
	Outputs []string `yaml:"outputs"`
	// Env is the environment the command sees, and all of it: NAME takes the
	// value NAME has in the environment of tj (and is left out when it has
	// none), and NAME=value sets it.
	Env []string `yaml:"env"`
}

// Target is one thing to build.
type Target struct {
	Name string
	Kind string
	// Spec has the fields of the kind of the target. It is nil when the
	// kind is missing or unknown.
	Spec Spec
}

// UnmarshalYAML reads a target in two steps: first only its kind (and name),
// then the whole entry into the struct of that kind, which rejects any field
// the kind does not have. It uses the unmarshal function of the decoder, so
// strictness, aliases, merge keys and line numbers are the library's.
func (t *Target) UnmarshalYAML(unmarshal func(any) error) error {
	var probe map[string]any
	if err := unmarshal(&probe); err != nil {
		return err
	}
	// The probe only picks the kind; a name or kind that yaml types as a number (name: 2024) is text.
	t.Name, t.Kind = probeText(probe["name"]), probeText(probe["kind"])
	if k, ok := kinds[t.Kind]; ok {
		spec := k.newSpec()
		if err := unmarshal(spec); err != nil {
			return err
		}
		t.Spec = spec
		t.Name, t.Kind = spec.base().Name, spec.base().Kind
	}
	return nil
}

// probeText is a value of the probe as text, "" when there is none.
func probeText(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// kind is a built-in kind of target: the struct a target of this kind is
// read into, how to check one and how to build one. A new kind is added here
// and nowhere else.
type kind struct {
	newSpec func() Spec
	check   func(Target) error
	run     func(context.Context, Options, *runDir, Target) (manifest.Manifest, error)
}

// kinds are the built-in kinds of target, by name.
var kinds = map[string]kind{
	"exec":    {newSpec: func() Spec { return &execSpec{} }, check: checkExec, run: runExec},
	"fileset": {newSpec: func() Spec { return &filesetSpec{} }, check: checkFileset, run: runFileset},
}

// kindNames lists the known kinds, sorted, for messages.
func kindNames() string {
	names := make([]string, 0, len(kinds))
	for name := range kinds {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// absErrHook lets a test make finding the absolute path of the directory fail.
var absErrHook = testhooks.NewErrHook()

// loadConfig reads and checks dir/tijolo-build.yml. Unknown fields are an
// error, so a misspelled field cannot silently do nothing.
func loadConfig(dir string) (Config, error) {
	data, err := os.ReadFile(filepath.Join(dir, configFile))
	if errors.Is(err, fs.ErrNotExist) {
		abs, absErr := filepath.Abs(dir) // say which directory, not "."
		if absErr = absErrHook.Apply(absErr); absErr != nil {
			abs = dir
		}
		return Config{}, merrors.Errorf("no %s in %s", configFile, abs)
	}
	if err != nil {
		return Config{}, merrors.Wrap(err)
	}
	var doc struct {
		Targets []Target `yaml:"targets"`
	}
	if err := decodeStrict(bytes.NewReader(data), &doc); errors.Is(err, io.EOF) {
		return Config{}, merrors.Errorf("%s is empty", configFile)
	} else if err != nil {
		// The detail comes first and the wrapping, which names the file, second (the merrors way).
		return Config{}, merrors.Wrap(err, merrors.WithMessagef("cannot read %s", configFile))
	}
	if len(doc.Targets) == 0 {
		return Config{}, merrors.Errorf("%s needs a targets list with at least one target", configFile)
	}

	seen := map[string]bool{}
	for i, t := range doc.Targets {
		switch {
		case t.Name == "":
			return Config{}, merrors.Errorf("%s: target %d has no name", configFile, i+1)
		case !label.ValidName(t.Name):
			return Config{}, merrors.Errorf("%s: %q is not a valid target name (letters, digits, - and _, and not starting with -)", configFile, t.Name)
		case seen[t.Name]:
			return Config{}, merrors.Errorf("%s: target %s is defined twice", configFile, t.Name)
		}
		seen[t.Name] = true
		if err := checkTarget(t); err != nil {
			return Config{}, err
		}
	}
	ordered, err := orderTargets(doc.Targets)
	if err != nil {
		return Config{}, err
	}
	return Config{Targets: ordered}, nil
}

// checkTarget checks a target against its kind.
func checkTarget(t Target) error {
	if t.Kind == "" {
		return merrors.Errorf("%s: target %s has no kind (known kinds: %s)", configFile, t.Name, kindNames())
	}
	k, ok := kinds[t.Kind]
	if !ok {
		return merrors.Errorf("%s: target %s has unknown kind %q (known kinds: %s)", configFile, t.Name, t.Kind, kindNames())
	}
	return k.check(t)
}

// uses lists the targets an exec target takes the outputs of (its inputs of
// the form :target).
func (s *execSpec) uses() []string {
	var uses []string
	for _, in := range s.Inputs {
		if name, ok := dependency(in); ok {
			uses = append(uses, name)
		}
	}
	return uses
}

// outputs lists the paths an exec target produces.
func (s *execSpec) outputs() []string { return s.Outputs }

// checkExec checks an exec target.
func checkExec(t Target) error {
	spec := t.Spec.(*execSpec)
	if strings.TrimSpace(spec.Command) == "" {
		return merrors.Errorf("%s: target %s is of kind exec and needs a command", configFile, t.Name)
	}
	names := map[string]bool{}
	for _, e := range spec.Env {
		name, _, _ := strings.Cut(e, "=")
		if strings.ContainsRune(e, 0) {
			return merrors.Errorf("%s: target %s: env entry %q has a NUL byte", configFile, t.Name, e)
		}
		if name == "" {
			return merrors.Errorf("%s: target %s: env entry %q must be NAME or NAME=value", configFile, t.Name, e)
		}
		if names[name] {
			return merrors.Errorf("%s: target %s: env lists %q twice", configFile, t.Name, name)
		}
		names[name] = true
	}
	if err := checkPathList(t, inputsRules, spec.Inputs); err != nil {
		return err
	}
	if err := checkPathList(t, outputsRules, spec.Outputs); err != nil {
		return err
	}
	return nil
}

// pathListRules says how a list of paths of a target is checked and how it is
// named in a message.
type pathListRules struct {
	// field is the name of the list in the file, one is an entry of it and many
	// is the entries, as a message says them.
	field, one, many string
	// labels is whether an entry may be a label (:name) of a target.
	labels bool
	// underOutDir is whether an entry may be under tj-out.
	underOutDir bool
	// nested is whether an entry may be inside another entry of the list.
	nested bool
}

var (
	// The inputs are paths of the project, or labels of targets.
	inputsRules = pathListRules{field: "inputs", one: "input", many: "inputs", labels: true}
	// The outputs are paths of the worktree of the target.
	outputsRules = pathListRules{field: "outputs", one: "output", many: "outputs", underOutDir: true}
)

// checkPathList checks a list of paths of a target against the rules.
func checkPathList(t Target, rules pathListRules, paths []string) error {
	seen := map[string]bool{}
	for _, p := range paths {
		if strings.HasPrefix(p, ":") && !rules.labels {
			return merrors.Errorf("%s: target %s: %s %q starts with a colon, which means a target in inputs; %s are paths", configFile, t.Name, rules.one, p, rules.many)
		}
		if strings.HasPrefix(p, ":") {
			// A label in a build file is read strictly: one spelling.
			l, err := label.Parse(p)
			if err != nil {
				// The label package names the label; this says where it was found.
				return merrors.Wrap(err, merrors.WithMessagef("in the inputs of target %s (%s)", t.Name, configFile))
			}
			if _, unsupported := targetName(l); unsupported != "" {
				return merrors.Wrap(merrors.Errorf("%q %s", p, unsupported), merrors.WithMessagef("in the inputs of target %s (%s)", t.Name, configFile))
			}
			if seen[p] {
				return merrors.Errorf("%s: target %s: inputs lists %q twice", configFile, t.Name, p)
			}
			seen[p] = true
			continue
		}
		if p == "." || !fs.ValidPath(p) || strings.Contains(p, `\`) {
			return merrors.Errorf("%s: target %s: %s entry %q must be a relative path inside the project, written with forward slashes and without . or ..", configFile, t.Name, rules.field, p)
		}
		if !rules.underOutDir && (p == outDir || strings.HasPrefix(p, outDir+"/")) {
			hint := ""
			if rules.labels {
				hint = "; use :target to take the outputs of a target"
			}
			return merrors.Errorf("%s: target %s: %s %q is under %s, where the outputs of the targets are copied%s", configFile, t.Name, rules.one, p, outDir, hint)
		}
		if seen[p] {
			return merrors.Errorf("%s: target %s: %s lists %q twice", configFile, t.Name, rules.field, p)
		}
		seen[p] = true
	}
	// A path inside another one that is listed would be given twice.
	for _, p := range paths {
		if rules.nested {
			break
		}
		for _, q := range paths {
			if strings.HasPrefix(p, q+"/") {
				return merrors.Errorf("%s: target %s: %s entry %q is inside %q, which is also listed", configFile, t.Name, rules.field, p, q)
			}
		}
	}
	return nil
}

// Patterns of the messages of the YAML library that mention Go types.
var (
	// goType matches the Go type that yaml names after an unknown field.
	goType = regexp.MustCompile(` in type .*$`)
	// mapForList matches a mapping where a list is expected (any list of Go values).
	mapForList = regexp.MustCompile(`cannot unmarshal !!map into \[\]\S+`)
	// valueForTarget matches a value that is not a mapping where a target is read.
	valueForTarget = regexp.MustCompile("cannot unmarshal !!(\\w+)( `[^`]*`)? into map\\[string\\]interface \\{\\}")
)

// decodeStrict decodes the single YAML document of r into out, rejecting
// unknown fields and anything after the first document. The messages of
// the YAML library are cleaned of the Go types they mention.
func decodeStrict(r io.Reader, out any) error {
	dec := yaml.NewDecoder(r)
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil {
		return friendly(err)
	}
	var extra yaml.Node
	switch err := dec.Decode(&extra); {
	case errors.Is(err, io.EOF):
		return nil
	case err != nil:
		return merrors.Wrap(friendly(err), merrors.WithMessage("invalid YAML after the first document"))
	default:
		return merrors.New("must hold a single YAML document")
	}
}

// friendly turns the errors of a YAML decode into messages without Go types.
func friendly(err error) error {
	var typeErr *yaml.TypeError
	if !errors.As(err, &typeErr) {
		if msg, ok := strings.CutPrefix(err.Error(), "yaml: "); ok { // a syntax error: "yaml: line 2: ..."
			return merrors.New(msg)
		}
		return err
	}
	lines := make([]string, 0, len(typeErr.Errors))
	for _, line := range typeErr.Errors {
		line = goType.ReplaceAllString(line, "")
		line = mapForList.ReplaceAllString(line, "a mapping where a list is expected (targets is a list of entries, each with a name)")
		line = valueForTarget.ReplaceAllStringFunc(line, func(m string) string {
			what := "a scalar"
			if strings.HasPrefix(m, "cannot unmarshal !!seq") {
				what = "a list"
			}
			return "a target must be a mapping with a name, a kind and the fields of its kind, not " + what
		})
		lines = append(lines, line)
	}
	return merrors.New(strings.Join(lines, "; "))
}
