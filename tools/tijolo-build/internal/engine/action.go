package engine

import (
	"strings"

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

// commandEnv is the environment of a command: the entries of its env list, each
// NAME with the value it has in host (a list of "KEY=value", the last one
// counts) or left out when host has none, and each NAME=value as it is.
func commandEnv(list, host []string) []string {
	env := []string{}
	for _, e := range list {
		if strings.Contains(e, "=") {
			env = append(env, e)
			continue
		}
		for i := len(host) - 1; i >= 0; i-- {
			if name, _, _ := strings.Cut(host[i], "="); name == e {
				env = append(env, host[i])
				break
			}
		}
	}
	return env
}
