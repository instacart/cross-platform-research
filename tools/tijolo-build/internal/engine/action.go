package engine

import (
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/actioncache"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/actionkey"
	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
)

// actionKeyOf is the key of the action of an exec target that is about to run: what
// the command is, what it is expected to produce, the environment it sees, and the
// key of the fileset of the files it will see (the manifest of its inputs).
func actionKeyOf(inputs key.Key, t Target, spec *execSpec, env []string) actioncache.ActionKey {
	return actionkey.Action{Kind: t.Kind, Command: spec.Command, Outputs: spec.Outputs, Env: env, Inputs: inputs}.Key()
}
