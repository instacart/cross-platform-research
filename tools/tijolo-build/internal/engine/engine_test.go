package engine

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestEngine(t *testing.T) {
	t.Run("run prints a greeting and succeeds", func(t *testing.T) {
		var out bytes.Buffer
		assert.Equal(t, 0, run(&out))
		assert.Equal(t, "Hello world\n", out.String())
	})
}
