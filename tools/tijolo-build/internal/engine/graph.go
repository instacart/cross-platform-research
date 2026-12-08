package engine

import (
	"github.com/instacart/go-merrors/merrors"
)

// checkReferences checks the references between targets (inputs written
// :name): the target must exist, declare outputs and be listed before the
// targets that use it, since they run in the order of the file.
func checkReferences(targets []Target) error {
	index := map[string]int{}
	for i, t := range targets {
		index[t.Name] = i
	}
	for i, t := range targets {
		for _, name := range usesOf(t) {
			at, ok := index[name]
			switch {
			case !ok:
				return merrors.Errorf("%s: target %s: input %q refers to a target that does not exist", configFile, t.Name, ":"+name)
			case len(outputsOf(targets[at])) == 0:
				return merrors.Errorf("%s: target %s: input %q refers to a target that declares no outputs", configFile, t.Name, ":"+name)
			case at >= i:
				return merrors.Errorf("%s: target %s: input %q refers to a target that is not listed before it (targets run in the order of the file)", configFile, t.Name, ":"+name)
			}
		}
	}
	return nil
}

// usesOf lists the targets a target takes the outputs of; a kind that has no
// references leaves the function out.
func usesOf(t Target) []string {
	if uses := kinds[t.Kind].uses; uses != nil {
		return uses(t)
	}
	return nil
}

// outputsOf lists the paths a target produces; a kind without outputs leaves
// the function out.
func outputsOf(t Target) []string {
	if outputs := kinds[t.Kind].outputs; outputs != nil {
		return outputs(t)
	}
	return nil
}
