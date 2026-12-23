package engine

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
)

func TestAction(t *testing.T) {
	t.Run("actionKeyOf is the same for the same action and changes with each part of it", func(t *testing.T) {
		target := Target{Name: "t", Kind: "exec"}
		spec := &execSpec{Command: "cp f g", Outputs: []string{"g"}}
		env := []string{"A=1"}
		inputs := plainFile("the files the command sees")
		keyOfAction := func(inputs key.Key, target Target, spec *execSpec, env []string) string {
			return actionKeyOf(inputs, target, spec, env).String()
		}
		base := keyOfAction(inputs, target, spec, env)

		assert.Equal(t, base, keyOfAction(inputs, target, spec, env))
		assert.Equal(t, base, keyOfAction(inputs, Target{Name: "other", Kind: "exec"}, spec, env), "the name of the target is not part of the action")
		assert.NotEqual(t, base, keyOfAction(inputs, target, &execSpec{Command: "cp f h", Outputs: []string{"g"}}, env))
		assert.NotEqual(t, base, keyOfAction(inputs, target, &execSpec{Command: "cp f g", Outputs: []string{"h"}}, env))
		assert.NotEqual(t, base, keyOfAction(inputs, target, spec, []string{"A=2"}))
		assert.NotEqual(t, base, keyOfAction(plainFile("other files"), target, spec, env), "the files are part of the action")
	})
}
