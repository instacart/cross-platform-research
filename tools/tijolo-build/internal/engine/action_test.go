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

	t.Run("commandEnv takes NAME from the host, sets NAME=value, and is never nil", func(t *testing.T) {
		host := map[string]string{"A": "1", "B": "2", "E": ""}

		for name, tc := range map[string]struct {
			list []string
			want []string
		}{
			"a name takes the value of the host":        {[]string{"A"}, []string{"A=1"}},
			"a name the host does not have is left out": {[]string{"MISSING"}, []string{}},
			"a name with an empty value is kept":        {[]string{"E"}, []string{"E="}},
			"a value is passed as it is":                {[]string{"C=x=y", "D="}, []string{"C=x=y", "D="}},
			"the order of the list is kept":             {[]string{"B", "A", "F=3"}, []string{"B=2", "A=1", "F=3"}},
			"an empty list is an empty environment":     {nil, []string{}},
		} {
			got := commandEnv(tc.list, host)

			assert.Equal(t, tc.want, got, name)
			assert.NotNil(t, got, name)
		}
	})
}
