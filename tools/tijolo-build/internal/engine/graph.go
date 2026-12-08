package engine

import (
	"strings"

	"github.com/instacart/go-merrors/merrors"
)

// orderTargets checks the references between targets and returns the targets
// in the order they run in: the targets in the order of the file, each one
// preceded by the targets whose outputs it uses (a depth-first walk that
// takes the targets it uses in the order its inputs list them). So the order
// depends only on the file, and a target is only moved up as far as what it
// needs. A dependency cycle is an error that names it.
// Target names must be unique, which loadConfig checks before it calls this.
func orderTargets(targets []Target) ([]Target, error) {
	byName := map[string]Target{}
	for _, t := range targets {
		byName[t.Name] = t
	}
	for _, t := range targets {
		for _, name := range t.Spec.uses() {
			used, ok := byName[name]
			switch {
			case !ok:
				return nil, merrors.Errorf("%s: target %s: input %q refers to a target that does not exist", configFile, t.Name, ":"+name)
			case len(used.Spec.outputs()) == 0:
				return nil, merrors.Errorf("%s: target %s: input %q refers to a target that declares no outputs", configFile, t.Name, ":"+name)
			}
		}
	}

	const (
		visiting = iota + 1
		done
	)
	state := map[string]int{}
	var path []string // the targets being visited, innermost last: a cycle is the part of it from a target seen again
	var ordered []Target
	var visit func(t Target) error
	visit = func(t Target) error {
		switch state[t.Name] {
		case done:
			return nil
		case visiting:
			cycle := path
			for i, name := range path {
				if name == t.Name {
					cycle = path[i:]
					break
				}
			}
			return merrors.Errorf("%s: dependency cycle: %s", configFile, strings.Join(append(cycle[:len(cycle):len(cycle)], t.Name), " -> "))
		}
		state[t.Name] = visiting
		path = append(path, t.Name)
		for _, name := range t.Spec.uses() {
			if err := visit(byName[name]); err != nil {
				return err
			}
		}
		path = path[:len(path)-1]
		state[t.Name] = done
		ordered = append(ordered, t)
		return nil
	}
	for _, t := range targets {
		if err := visit(t); err != nil {
			return nil, err
		}
	}
	return ordered, nil
}
