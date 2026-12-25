package engine

import (
	"fmt"
	"io"
	"strings"

	"github.com/instacart/go-merrors/merrors"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/label"
)

// usage is what tj prints for help, and after a mistake on the command line.
const usage = `usage: tj build [--keep] [--no-cache | --check-determinism] [:target ...]
                                          build the targets, with the targets they use (all of
                                          them by default); --keep leaves the worktrees of the
                                          actions and prints where they are; --no-cache runs
                                          every target, without the actions the cache
                                          remembers (the outputs are still stored);
                                          --check-determinism runs every target and fails
                                          when its outputs are not the ones the cache
                                          remembers for the same action
       tj resolve :target[:/path]         build the target, with the targets it uses, and print the
                                          key of its outputs, or of one file of them (the commands'
                                          output goes to standard error)
       tj list                            list the targets, in the order they run in
       tj help                            print this text
tj with no arguments is the same as tj build
`

// usageError is a mistake on the command line: tj exits with 2, not with 1.
type usageError struct{ merrors.BaseError }

func usageErrorf(format string, args ...any) error {
	return &usageError{merrors.NewBaseError(merrors.WithMessagef(format, args...))}
}

// command is a command line, parsed.
type command struct {
	// name is "build", "resolve", "list" or "help".
	name string
	// targets are the names of the targets to build, without the colon; none
	// means all of them.
	targets []string
	// keep says that the worktrees of the actions are not removed.
	keep bool
	// noCache says that the actions in the cache are not used, neither looked
	// up nor recorded: every target runs.
	noCache bool
	// checkDeterminism says that every target runs and its outputs are compared
	// with what its action produced the last time. It does not go with noCache.
	checkDeterminism bool
	// file is the path of one file of the outputs of the target that resolve
	// prints the key of; empty means all of them.
	file string
}

// parseArgs reads the arguments after the program name. No arguments is
// "build" with every target. A target is written :name, like a reference in
// the inputs of a target.
func parseArgs(args []string) (command, error) {
	if len(args) == 0 {
		return command{name: "build"}, nil
	}
	switch args[0] {
	case "help", "-h", "--help":
		if len(args) > 1 {
			return command{}, usageErrorf("%s takes no arguments, got %q", args[0], args[1])
		}
		return command{name: "help"}, nil
	case "list":
		if len(args) > 1 {
			return command{}, usageErrorf("list takes no arguments, got %q", args[1])
		}
		return command{name: "list"}, nil
	case "build":
		var targets []string
		keep, noCache, check := false, false, false
		for _, arg := range args[1:] {
			switch {
			case arg == "--keep":
				keep = true
				continue
			case arg == "--no-cache":
				noCache = true
				continue
			case arg == "--check-determinism":
				check = true
				continue
			case strings.HasPrefix(arg, "-"):
				return command{}, usageErrorf("unknown option %q", arg)
			}
			name, err := parseTarget(arg)
			if err != nil {
				return command{}, err
			}
			targets = append(targets, name)
		}
		if noCache && check {
			return command{}, usageErrorf("--no-cache and --check-determinism cannot be used together")
		}
		return command{name: "build", targets: targets, keep: keep, noCache: noCache, checkDeterminism: check}, nil
	case "resolve":
		if len(args) != 2 {
			return command{}, usageErrorf("resolve takes exactly one label, like :app or :app:/bin/app")
		}
		if strings.HasPrefix(args[1], "-") {
			return command{}, usageErrorf("unknown option %q", args[1])
		}
		name, file, err := parseResolved(args[1])
		if err != nil {
			return command{}, err
		}
		return command{name: "resolve", targets: []string{name}, file: file}, nil
	default:
		if strings.HasPrefix(args[0], ":") {
			return command{}, usageErrorf("unknown command %q (did you mean: tj build %s)", args[0], strings.Join(args, " "))
		}
		return command{}, usageErrorf("unknown command %q", args[0])
	}
}

// actions is what the cache does with the actions for this command.
func (c command) actions() actionMode {
	switch {
	case c.noCache:
		return skipActions
	case c.checkDeterminism:
		return checkActions
	}
	return useActions
}

// parseTarget reads a target as it is typed on the command line, and returns its
// name. What a person types is read leniently: .:name is :name.
func parseTarget(arg string) (string, error) {
	l, err := label.Normalize(arg)
	if err != nil {
		return "", usageErrorf("%v", err) // it names the label once
	}
	name, unsupported := targetName(l)
	if unsupported != "" {
		return "", usageErrorf("%q %s", arg, unsupported)
	}
	return name, nil
}

// parseResolved reads what tj resolve is given: a target, :name, or a file of its
// outputs, :name:/path. It returns the name of the target and the path ("" for
// the whole outputs).
func parseResolved(arg string) (name, file string, err error) {
	l, err := label.Normalize(arg)
	if err != nil {
		return "", "", usageErrorf("%v", err) // it names the label once
	}
	if l.Dir == "." && len(l.Segments) == 2 && l.Segments[1].Kind == label.PathPart {
		return l.Target(), l.Path(), nil
	}
	name, err = parseTarget(arg)
	return name, "", err
}

// selectTargets returns the targets to run: the ones named and, before them,
// the targets they use, in the order cfg.Targets has (the order they run in).
// No names means every target.
func selectTargets(cfg Config, names []string) ([]Target, error) {
	if len(names) == 0 {
		return cfg.Targets, nil
	}
	byName := map[string]Target{}
	var known []string
	for _, t := range cfg.Targets {
		byName[t.Name] = t
		known = append(known, ":"+t.Name)
	}
	needed := map[string]bool{}
	var need func(name string)
	need = func(name string) {
		if needed[name] {
			return
		}
		needed[name] = true
		for _, used := range byName[name].Spec.uses() {
			need(used)
		}
	}
	for _, name := range names {
		if _, ok := byName[name]; !ok {
			return nil, usageErrorf("no target %q in %s (targets: %s)", ":"+name, configFile, strings.Join(known, ", "))
		}
		need(name)
	}
	var selected []Target
	for _, t := range cfg.Targets {
		if needed[t.Name] {
			selected = append(selected, t)
		}
	}
	return selected, nil
}

// listTargets writes one line for each target, in the order they run in: its
// name as it is written on the command line, its kind and, when it has any,
// the targets it uses ("uses") and the paths it produces ("outputs").
func listTargets(w io.Writer, targets []Target) {
	for _, t := range targets {
		line := fmt.Sprintf(":%s  %s", t.Name, t.Kind)
		if uses := t.Spec.uses(); len(uses) > 0 {
			line += "  uses :" + strings.Join(uses, ", :")
		}
		if outputs := t.Spec.outputs(); len(outputs) > 0 {
			line += "  outputs " + strings.Join(outputs, ", ")
		}
		fmt.Fprintln(w, line)
	}
}

// printUsage writes the usage text.
func printUsage(w io.Writer) { fmt.Fprint(w, usage) }
