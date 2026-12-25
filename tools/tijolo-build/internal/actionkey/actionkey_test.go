package actionkey

import (
	"crypto/sha256"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/instacart/cross-platform-research/tools/tijolo-build/internal/key"
)

func TestAction(t *testing.T) {
	inputs := key.Key{Domain: key.Det, Mode: key.Fileset, Sum: sha256.Sum256([]byte("inputs"))}
	base := Action{Kind: "exec", Command: "cp a b", Outputs: []string{"b", "c"}, Env: []string{"A=1", "B=2"}, Inputs: inputs}

	t.Run("the same action has the same key", func(t *testing.T) {
		assert.Equal(t, base.Key(), base.Key())
	})

	t.Run("the key does not change by accident", func(t *testing.T) {
		// A change here means every recorded action is lost: it is a decision to
		// make, together with a new marker.
		assert.Equal(t, "aef3ac5481c535f174a39c0ca596de739e6afbfa32ad4b4be73ae769db63bb6e", base.Key().String())
	})

	t.Run("each field changes the key", func(t *testing.T) {
		other := key.Key{Domain: key.Det, Mode: key.Fileset, Sum: sha256.Sum256([]byte("other"))}
		for name, a := range map[string]Action{
			"kind":    {Kind: "other", Command: base.Command, Outputs: base.Outputs, Env: base.Env, Inputs: base.Inputs},
			"command": {Kind: base.Kind, Command: "cp a c", Outputs: base.Outputs, Env: base.Env, Inputs: base.Inputs},
			"outputs": {Kind: base.Kind, Command: base.Command, Outputs: []string{"b"}, Env: base.Env, Inputs: base.Inputs},
			"env":     {Kind: base.Kind, Command: base.Command, Outputs: base.Outputs, Env: []string{"A=1", "B=3"}, Inputs: base.Inputs},
			"inputs":  {Kind: base.Kind, Command: base.Command, Outputs: base.Outputs, Env: base.Env, Inputs: other},
		} {
			assert.NotEqual(t, base.Key(), a.Key(), name)
		}
	})

	t.Run("the order and the repeats of the outputs do not matter", func(t *testing.T) {
		a := base
		a.Outputs = []string{"c", "b", "c"}

		assert.Equal(t, base.Key(), a.Key())
	})

	t.Run("the order of the environment does not matter, and the last value of a name wins", func(t *testing.T) {
		a := base
		a.Env = []string{"B=2", "A=0", "A=1"}

		assert.Equal(t, base.Key(), a.Key())
	})

	t.Run("an entry of the environment with no equals sign is its own name", func(t *testing.T) {
		a, b := base, base
		a.Env = []string{"LONE", "LONE"}
		b.Env = []string{"LONE"}

		assert.Equal(t, b.Key(), a.Key())
		assert.NotEqual(t, base.Key(), b.Key())
	})

	t.Run("fields that run together are told apart", func(t *testing.T) {
		a, b := base, base
		a.Outputs = []string{"ab", "c"}
		b.Outputs = []string{"a", "bc"}
		c, d := base, base
		c.Kind, c.Command = "ex", "ec"
		d.Kind, d.Command = "exe", "c"

		assert.NotEqual(t, a.Key(), b.Key())
		assert.NotEqual(t, c.Key(), d.Key())
	})

	t.Run("no outputs and no environment have a key", func(t *testing.T) {
		a := Action{Kind: "exec", Command: "true", Inputs: inputs}

		assert.NotEqual(t, base.Key(), a.Key())
		assert.Equal(t, a.Key(), Action{Kind: "exec", Command: "true", Outputs: []string{}, Env: []string{}, Inputs: inputs}.Key())
	})
}
