package engine

import (
	"fmt"
	"strings"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/label"
)

// targetName returns the name of the target a label refers to when the label is
// exactly :name. Any other well-formed label (a path, a fileset, a directory)
// is not supported yet: the second result then says why, in words that follow
// the label ("... refers to ...").
func targetName(l label.Label) (name, unsupported string) {
	switch {
	case l.Dir != ".":
		return "", fmt.Sprintf("refers to a target in another directory, which is not supported yet (there is one %s)", configFile)
	case len(l.Segments) > 1:
		return "", fmt.Sprintf("refers to a part of the outputs of a target, which is not supported yet; use :%s for all of them", l.Target())
	}
	return l.Target(), ""
}

// dependency returns the name of the target whose outputs an input takes (the
// input ":name"), and false for a path of the project. A colon input that is not a
// label that targetName accepts is not a dependency either: it is read as a path
// of the project and fails there.
func dependency(input string) (name string, ok bool) {
	if !strings.HasPrefix(input, ":") {
		return "", false
	}
	l, err := label.Parse(input)
	if err != nil {
		return "", false
	}
	name, unsupported := targetName(l)
	return name, unsupported == ""
}
